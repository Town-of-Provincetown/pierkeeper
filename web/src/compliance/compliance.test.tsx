import { describe, it, expect, afterEach, beforeEach, vi } from "vitest";
import { fireEvent } from "@testing-library/react";
import { http, HttpResponse } from "msw";
import { Route, Routes } from "react-router";

vi.mock("maplibre-gl", async () => (await import("../test/maplibreMock")).maplibreModule);

import { mapMock } from "../test/maplibreMock";
import { renderWithProviders, screen, waitFor, within } from "../test/renderWithProviders";
import { server, defaultMe } from "../test/server";
import { AppLayout } from "../nav/AppLayout";
import ComplianceOverview from "./ComplianceOverview";
import PlatformPeople from "./PlatformPeople";
import ProgramPage from "./ProgramPage";
import EvidencePage from "./EvidencePage";
import { oneYearAfter, todayInMassachusetts } from "./shared";

const API = `${window.location.origin}/api/v1`;
const ops = { ...defaultMe, email: "ops@harbor.app", displayName: "Olive Ops", realm: "platform", role: "", isPlatformAdmin: true };
const OPS = "11111111-1111-1111-1111-111111111111";
const PETE = "22222222-2222-2222-2222-222222222222";
// The list answers one page (#315). Each account gets the fields that the test does not set.
type Acct = Record<string, unknown>;
const full = (p: Acct) => ({ hasPassword: true, emailVerified: true, locked: false, municipalities: [], ...p });
const pageOf = (list: Acct[]) => ({ accounts: list.map(full), total: list.length, page: 1, pageSize: 50 });

const ORIGINAL_INNER_WIDTH = window.innerWidth;
function setViewportWidth(width: number) {
  Object.defineProperty(window, "innerWidth", { writable: true, configurable: true, value: width });
  fireEvent(window, new Event("resize"));
}
beforeEach(() => {
  mapMock.reset();
});

afterEach(() => {
  setViewportWidth(ORIGINAL_INNER_WIDTH);
});

describe("compliance overview", () => {
  it("lists each requirement with its state, action and link (AC 8)", async () => {
    server.use(http.get(`${API}/admin/compliance/overview`, () => HttpResponse.json({
      today: "2026-11-02",
      items: [
        { key: "drill", area: "incidents", title: "Yearly incident drill", state: "missing", action: "Run a practice incident drill and record it.", link: "/console/compliance/incidents" },
        { key: "program.review", area: "program", title: "Yearly program review", state: "ok", action: "", link: "/console/compliance/program", dueOn: "2027-11-02" },
      ],
    })));
    const { container } = renderWithProviders(<ComplianceOverview />, { route: "/console/compliance", path: "/console/compliance", apex: true });
    expect(await screen.findByText("1 of 2 requirements need a super user.")).toBeInTheDocument();
    expect(container.querySelector(".tideline-surface.tideline-type")).not.toBeNull();
    expect(screen.getByText("1 not done")).toBeInTheDocument();
    expect(screen.getByText("1 OK")).toBeInTheDocument();

    const drill = screen.getByText("Yearly incident drill", { selector: "div" }).closest("li")!;
    expect(within(drill).getByText("Not done")).toBeInTheDocument();
    expect(drill.querySelector('svg[data-state="asked_for"][data-shape="halo-dot"]')).not.toBeNull();
    expect(within(drill).getByText("Run a practice incident drill and record it.")).toBeInTheDocument();
    expect(within(drill).getByRole("link", { name: /Open/ })).toHaveAttribute("href", "/console/compliance/incidents");

    const review = screen.getByText("Yearly program review", { selector: "div" }).closest("li")!;
    expect(within(review).getByText("OK")).toBeInTheDocument();
    expect(review.querySelector('svg[data-state="held"][data-shape="dot"]')).not.toBeNull();
    const dueEl = within(review).getByText("Due November 2, 2027");
    expect(dueEl).toHaveClass("tideline-mono", "tideline-tabular");
  });

  it("renders late, due_soon, current, and error states with Tideline StateGlyphs", async () => {
    server.use(http.get(`${API}/admin/compliance/overview`, () => HttpResponse.json({
      today: "2026-11-02",
      items: [
        { key: "late.item", area: "incidents", title: "Overdue drill", state: "late", action: "Run drill now.", link: "/console/compliance/incidents", dueOn: "2026-10-01" },
        { key: "soon.item", area: "training", title: "Briefing due soon", state: "due_soon", action: "Confirm briefing.", link: "/console/compliance/training", dueOn: "2026-11-20" },
      ],
    })));
    const { container } = renderWithProviders(<ComplianceOverview />, { route: "/console/compliance", path: "/console/compliance", apex: true });
    expect(await screen.findByText("2 of 2 requirements need a super user.")).toBeInTheDocument();
    expect(screen.getByText("1 late")).toBeInTheDocument();
    expect(screen.getByText("1 due soon")).toBeInTheDocument();
    expect(container.querySelector('svg[data-state="lapses_soon"][data-shape="ringed-dot"]')).not.toBeNull();
    expect(container.querySelector('svg[data-state="in_grace"][data-shape="half-dot"]')).not.toBeNull();

    server.use(http.get(`${API}/admin/compliance/overview`, () => HttpResponse.json({
      today: "2026-11-02",
      items: [{ key: "ok.item", area: "program", title: "Review", state: "ok", action: "", link: "/console/compliance/program" }],
    })));
    renderWithProviders(<ComplianceOverview />, { route: "/console/compliance", path: "/console/compliance", apex: true });
    expect(await screen.findByText("Everything is current.")).toBeInTheDocument();

    server.use(http.get(`${API}/admin/compliance/overview`, () => HttpResponse.json({ message: "db down" }, { status: 500 })));
    renderWithProviders(<ComplianceOverview />, { route: "/console/compliance", path: "/console/compliance", apex: true });
    expect(await screen.findByRole("alert")).toHaveTextContent("The overview could not be loaded. Reload the page to try again.");
  });

  it("renders inside the hovering Console shell at 1440 px and 390 px viewports", async () => {
    server.use(
      http.get(`${API}/auth/me`, () => HttpResponse.json(ops)),
      http.get(`${API}/admin/compliance/overview`, () => HttpResponse.json({
        today: "2026-11-02",
        items: [
          { key: "drill", area: "incidents", title: "Yearly incident drill", state: "missing", action: "Run drill.", link: "/console/compliance/incidents" },
        ],
      })),
    );
    for (const width of [1440, 390]) {
      setViewportWidth(width);
      const { container, unmount } = renderWithProviders(
        <Routes>
          <Route element={<AppLayout />}>
            <Route path="/console/compliance" element={<ComplianceOverview />} />
          </Route>
        </Routes>,
        { route: "/console/compliance", apex: true },
      );
      expect(await screen.findByText("1 of 1 requirements need a super user.")).toBeInTheDocument();
      expect(container.querySelector('[data-console-shell="true"]')).toHaveAttribute("data-console-position", "half");
      expect(container.querySelector('[data-console-pill="true"]')).toHaveClass("tideline-glass-place");
      expect(container.querySelector('[data-console-grip="true"]')).toHaveTextContent("Console");
      expect(container.querySelector('[data-sheet-card="1"]')).toHaveClass("tideline-glass-desk", "tideline-console-sheet");
      expect(container.querySelector('[data-console-chart-layer="1"]')).toBeInTheDocument();
      expect(container.querySelector('[data-veil-backdrop="1"]')).toBeNull();
      expect(container.querySelector(".tideline-surface.tideline-type")).not.toBeNull();
      unmount();
    }
  });
});

describe("super users", () => {
  const people = [
    { id: OPS, email: "ops@harbor.app", name: "Olive Ops", status: "active", superUser: true, createdAt: "2026-01-01T00:00:00Z" },
  ];
  const pete = { id: PETE, email: "pete@x.test", name: "Pete Whinn", status: "active", superUser: false, createdAt: "2026-01-01T00:00:00Z" };

  it("finds an account and makes it a super user (AC 2)", async () => {
    let promoted = false;
    server.use(
      http.get(`${API}/auth/me`, () => HttpResponse.json(ops)),
      http.get(`${API}/admin/platform/people`, ({ request }) => {
        const q = new URL(request.url).searchParams.get("q");
        return HttpResponse.json(pageOf(q ? [{ ...pete, superUser: promoted }] : people));
      }),
      http.put(`${API}/admin/platform/people/${PETE}/super-user`, async ({ request }) => {
        promoted = ((await request.json()) as { superUser: boolean }).superUser;
        return HttpResponse.json(full({ ...pete, superUser: promoted }));
      }),
    );
    const { user } = renderWithProviders(<PlatformPeople />, { route: "/console/platform/people", path: "/console/platform/people", apex: true });
    expect(await screen.findByRole("heading", { name: "User Accounts", level: 1 })).toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: /Every account/i })).not.toBeInTheDocument();
    // You cannot remove your own role: the button is disabled.
    await user.click(await screen.findByRole("button", { name: /Olive Ops/ }));
    const mePanel = await screen.findByRole("region", { name: "Manage Olive Ops" });
    expect(within(mePanel).getByRole("button", { name: "Remove super user role" })).toBeDisabled();
    expect(within(mePanel).getByText("Another super user must remove your role.")).toBeInTheDocument();

    await user.type(screen.getByRole("searchbox", { name: "Email, name or phone" }), "pete");
    await user.click(await screen.findByRole("button", { name: "Pete Whinn" }));
    const petePanel = await screen.findByRole("region", { name: "Manage Pete Whinn" });
    await user.click(within(petePanel).getByRole("button", { name: "Make super user" }));
    expect(await screen.findByText("Pete Whinn is now a super user. They get an email that says so.")).toBeInTheDocument();
    const peteRow = (await screen.findByRole("button", { name: "Pete Whinn" })).closest("tr")!;
    expect(await within(peteRow).findByText("Superuser")).toBeInTheDocument();
  });

  it("shows the phone of an account that has no email", async () => {
    const pat = { id: PETE, email: "", phone: "+15085550142", name: "Pat Phone", status: "active", superUser: false, createdAt: "2026-01-01T00:00:00Z" };
    server.use(
      http.get(`${API}/auth/me`, () => HttpResponse.json(ops)),
      http.get(`${API}/admin/platform/people`, ({ request }) => HttpResponse.json(pageOf(new URL(request.url).searchParams.get("q") ? [pat] : people))),
    );
    const { user } = renderWithProviders(<PlatformPeople />, { route: "/console/platform/people", path: "/console/platform/people", apex: true });
    await user.type(await screen.findByRole("searchbox", { name: "Email, name or phone" }), "pat");
    const row = (await screen.findByRole("button", { name: "Pat Phone" })).closest("tr")!;
    expect(within(row).getByText("(508) 555-0142")).toBeInTheDocument();
  });

  it("asks before it removes a role, and shows the server's reason (AC 3, AC 4)", async () => {
    server.use(
      http.get(`${API}/auth/me`, () => HttpResponse.json(ops)),
      http.get(`${API}/admin/platform/people`, () => HttpResponse.json(pageOf([...people, { ...pete, superUser: true }]))),
      http.put(`${API}/admin/platform/people/${PETE}/super-user`, () =>
        HttpResponse.json({ message: "This is the last super user. Make someone else a super user first." }, { status: 409 })),
    );
    const { user } = renderWithProviders(<PlatformPeople />, { route: "/console/platform/people", path: "/console/platform/people", apex: true });
    await user.click(await screen.findByRole("button", { name: "Pete Whinn" }));
    const panel = await screen.findByRole("region", { name: "Manage Pete Whinn" });
    await user.click(within(panel).getByRole("button", { name: "Remove super user role" }));
    expect(within(panel).getByText(/Remove Pete Whinn's super user role\?/)).toBeInTheDocument();
    await user.click(within(panel).getByRole("button", { name: "Remove the role" }));
    expect(await screen.findByText("This is the last super user. Make someone else a super user first.")).toBeInTheDocument();
  });
});

describe("super users who hold a program role", () => {
  const SAM = "33333333-3333-3333-3333-333333333333";
  const extra = { hasPassword: true, emailVerified: true, locked: false, municipalities: [] };
  const page = (accounts: unknown[]) => HttpResponse.json({ accounts, total: accounts.length, page: 1, pageSize: 50 });
  const olive = { id: OPS, email: "ops@harbor.app", name: "Olive Ops", status: "active", superUser: true, programRole: "responsible", createdAt: "2026-01-01T00:00:00Z", ...extra };
  const pete = { id: PETE, email: "pete@x.test", name: "Pete Whinn", status: "active", superUser: true, programRole: "backup", createdAt: "2026-01-01T00:00:00Z", ...extra };
  const sam = { id: SAM, email: "sam@x.test", name: "Sam Super", status: "active", superUser: true, createdAt: "2026-01-01T00:00:00Z", ...extra };

  it("asks for the new backup in the same step, and sends it with the change", async () => {
    let sent: unknown;
    server.use(
      http.get(`${API}/auth/me`, () => HttpResponse.json(ops)),
      http.get(`${API}/admin/platform/people`, () => (sent ? page([olive, { ...sam, programRole: "backup" }]) : page([olive, pete, sam]))),
      http.put(`${API}/admin/platform/people/${PETE}/super-user`, async ({ request }) => {
        sent = await request.json();
        return HttpResponse.json({ ...pete, superUser: false, programRole: undefined });
      }),
    );
    const { user } = renderWithProviders(<PlatformPeople />, { route: "/console/platform/people", path: "/console/platform/people", apex: true });
    const row = (await screen.findByRole("button", { name: "Pete Whinn" })).closest("tr")!;
    expect(within(row).getByText("Program backup")).toBeInTheDocument();
    await user.click(within(row).getByRole("button", { name: "Pete Whinn" }));
    const panel = await screen.findByRole("region", { name: "Manage Pete Whinn" });
    await user.click(within(panel).getByRole("button", { name: "Remove super user role" }));
    expect(within(panel).getByText(/Pete Whinn is the program's backup\. Choose the new backup\./)).toBeInTheDocument();
    const confirmButton = within(panel).getByRole("button", { name: "Remove the role" });
    expect(confirmButton).toBeDisabled();
    // Only a super user with no program role can take it: not Pete, not Olive (the responsible person).
    const choice = within(panel).getByRole("combobox", { name: "New backup" });
    expect(within(choice).getAllByRole("option").map((o) => o.textContent)).toEqual(["Choose a super user", "Sam Super"]);
    await user.selectOptions(choice, SAM);
    await user.click(confirmButton);
    expect(await screen.findByText("Pete Whinn is no longer a super user. Sam Super is now the program's backup.")).toBeInTheDocument();
    expect(sent).toEqual({ superUser: false, replacementId: SAM });
  });

  it("opens grouped row actions via row click without a Manage button, and toggles closed", async () => {
    server.use(
      http.get(`${API}/auth/me`, () => HttpResponse.json(ops)),
      http.get(`${API}/admin/platform/people`, () => page([olive, pete, sam])),
    );
    const { user } = renderWithProviders(<PlatformPeople />, { route: "/console/platform/people", path: "/console/platform/people", apex: true });
    const row = (await screen.findByRole("button", { name: "Pete Whinn" })).closest("tr")!;
    expect(screen.queryByRole("button", { name: /^Manage/ })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Remove super user role" })).not.toBeInTheDocument();
    await user.click(within(row).getByRole("button", { name: "Pete Whinn" }));
    const panel = await screen.findByRole("region", { name: "Manage Pete Whinn" });
    expect(within(panel).getByRole("region", { name: "Sign-in help" })).toBeInTheDocument();
    const access = within(panel).getByRole("region", { name: "Access" });
    expect(within(access).getByRole("button", { name: "Remove super user role" })).toHaveAccessibleDescription(
      "The person keeps the account but loses the platform console. You choose the new program backup in the next step.",
    );
    await user.click(within(row).getByRole("button", { name: "Pete Whinn" }));
    expect(screen.queryByRole("region", { name: "Manage Pete Whinn" })).not.toBeInTheDocument();
  });

  it("shows the server's refusal of the new person under the choice", async () => {
    server.use(
      http.get(`${API}/auth/me`, () => HttpResponse.json(ops)),
      http.get(`${API}/admin/platform/people`, () => page([olive, pete, sam])),
      http.put(`${API}/admin/platform/people/${PETE}/status`, () =>
        HttpResponse.json({ message: "Choose another active super user as the new backup.", field: "replacementId" }, { status: 409 })),
    );
    const { user } = renderWithProviders(<PlatformPeople />, { route: "/console/platform/people", path: "/console/platform/people", apex: true });
    await user.click(await screen.findByRole("button", { name: "Pete Whinn" }));
    const panel = await screen.findByRole("region", { name: "Manage Pete Whinn" });
    await user.click(within(panel).getByRole("button", { name: "Block from PierKeeper" }));
    await user.selectOptions(within(panel).getByRole("combobox", { name: "New backup" }), SAM);
    await user.click(within(within(panel).getByRole("group", { name: "Confirm" })).getByRole("button", { name: "Block from PierKeeper" }));
    expect(await within(panel).findByText("Choose another active super user as the new backup.")).toBeInTheDocument();
    expect(within(panel).getByRole("combobox", { name: "New backup" })).toBeInTheDocument();
  });

  it("says what to do when no other super user can take the role", async () => {
    server.use(
      http.get(`${API}/auth/me`, () => HttpResponse.json(ops)),
      http.get(`${API}/admin/platform/people`, () => page([olive, pete])),
    );
    const { user } = renderWithProviders(<PlatformPeople />, { route: "/console/platform/people", path: "/console/platform/people", apex: true });
    await user.click(await screen.findByRole("button", { name: "Pete Whinn" }));
    const panel = await screen.findByRole("region", { name: "Manage Pete Whinn" });
    await user.click(within(panel).getByRole("button", { name: "Remove super user role" }));
    expect(within(panel).getByText(/No other super user can take this role\. Use the filter "Superusers" or search above/)).toBeInTheDocument();
    expect(within(panel).getByRole("button", { name: "Remove the role" })).toBeDisabled();
  });
});

describe("program", () => {
  const program = {
    legalEntity: "Town of Provincetown", emailsEnabled: false, legalConfirmedBy: "", legalNotes: "", backupContact: "", counselContact: "", municipalContacts: "", responsibleId: OPS, backupId: PETE,
    superUsers: [{ id: OPS, name: "Arel English", email: "arel@x.test" }, { id: PETE, name: "Pete Whinn", email: "pete@x.test" }],
    reviewQuestions: [{ key: "program_text", text: "The program still describes how we work." }, { key: "access", text: "Only people who need it have access." }],
    reviews: [],
  };

  it("turns the compliance emails on and off, and keeps the unsaved edits", async () => {
    const sent: unknown[] = [];
    server.use(
      http.get(`${API}/admin/compliance/program`, () => HttpResponse.json(program)),
      http.put(`${API}/admin/compliance/emails`, async ({ request }) => {
        const body = (await request.json()) as { enabled: boolean };
        sent.push(body);
        return HttpResponse.json({ ...program, emailsEnabled: body.enabled });
      }),
    );
    const { user } = renderWithProviders(<ProgramPage />, { route: "/console/compliance/program", path: "/console/compliance/program", apex: true });
    const section = (await screen.findByRole("heading", { name: "Compliance emails" })).closest("section")!;
    expect(within(section).getByRole("status")).toHaveTextContent("The compliance emails are off.");
    const entity = screen.getByLabelText("Legal entity that operates PierKeeper");
    await user.type(entity, " (edited)");

    await user.click(within(section).getByRole("button", { name: "Turn on the emails" }));
    expect(await within(section).findByRole("button", { name: "Turn off the emails" })).toBeInTheDocument();
    expect(within(section).getByRole("status")).toHaveTextContent("The compliance emails are on.");
    expect(entity).toHaveValue("Town of Provincetown (edited)");

    await user.click(within(section).getByRole("button", { name: "Turn off the emails" }));
    expect(await within(section).findByRole("button", { name: "Turn on the emails" })).toBeInTheDocument();
    expect(sent).toEqual([{ enabled: true }, { enabled: false }]);
    expect(document.querySelectorAll("form form")).toHaveLength(0);
  });

  it("shows and autosaves the program (AC 5)", async () => {
    const puts: Record<string, unknown>[] = [];
    server.use(
      http.get(`${API}/admin/compliance/program`, () => HttpResponse.json(program)),
      http.put(`${API}/admin/compliance/program`, async ({ request }) => {
        const body = (await request.json()) as Record<string, unknown>;
        puts.push(body);
        return HttpResponse.json({ ...program, ...body });
      }),
    );
    const { user } = renderWithProviders(<ProgramPage />, { route: "/console/compliance/program", path: "/console/compliance/program", apex: true });
    const entity = await screen.findByLabelText("Legal entity that operates PierKeeper");
    expect(entity).toHaveValue("Town of Provincetown");
    expect(screen.getByLabelText("Responsible person")).toHaveDisplayValue("Arel English");
    expect(screen.getByLabelText("Backup")).toHaveDisplayValue("Pete Whinn");
    expect(screen.queryByRole("button", { name: "Save" })).not.toBeInTheDocument();

    // Clearing Legal entity blocks invalid requests without losing the draft.
    await user.clear(entity);
    fireEvent.blur(entity);
    expect(await screen.findByText("Enter the legal entity that operates PierKeeper.")).toBeInTheDocument();
    expect(puts).toHaveLength(0);

    await user.type(entity, "PierKeeper Inc.");
    fireEvent.blur(entity);
    const form = screen.getByRole("form", { name: "Security program" });
    expect(await within(form).findByText("Saved ✓")).toBeInTheDocument();
    expect(puts[0]).toMatchObject({ legalEntity: "PierKeeper Inc.", legalConfirmedBy: "", legalNotes: "", backupContact: "", counselContact: "", municipalContacts: "", responsibleId: OPS, backupId: PETE });
    expect(screen.getByLabelText("Legal entity that operates PierKeeper")).toHaveValue("PierKeeper Inc.");
  });

  it("blocks same backup inline and shows the server's field error with Retry", async () => {
    const SAM = "33333333-3333-3333-3333-333333333333";
    let putCalls = 0;
    let fail = true;
    server.use(
      http.get(`${API}/admin/compliance/program`, () => HttpResponse.json({
        ...program,
        superUsers: [...program.superUsers, { id: SAM, name: "Sam Super", email: "sam@x.test" }],
      })),
      http.put(`${API}/admin/compliance/program`, async ({ request }) => {
        putCalls += 1;
        const body = (await request.json()) as Record<string, unknown>;
        if (fail) {
          return HttpResponse.json({ message: "Choose an active super user.", field: "backupId" }, { status: 400 });
        }
        return HttpResponse.json({ ...program, ...body });
      }),
    );
    const { user } = renderWithProviders(<ProgramPage />, { route: "/console/compliance/program", path: "/console/compliance/program", apex: true });
    await user.selectOptions(await screen.findByLabelText("Backup"), OPS);
    expect(screen.getByText("The backup must be a different person.")).toBeInTheDocument();
    expect(putCalls).toBe(0);

    await user.selectOptions(screen.getByLabelText(/^Backup/), SAM);
    expect(await screen.findByText("Choose an active super user.")).toBeInTheDocument();
    const form = screen.getByRole("form", { name: "Security program" });
    expect(within(form).getByRole("button", { name: "Retry" })).toBeInTheDocument();
    expect(putCalls).toBe(1);

    fail = false;
    await user.click(within(form).getByRole("button", { name: "Retry" }));
    expect(await within(form).findByText("Saved ✓")).toBeInTheDocument();
    expect(putCalls).toBe(2);
  });

  it("records a review with the checklist and a default next date one year later (AC 6)", async () => {
    let body: Record<string, unknown> | null = null;
    server.use(
      http.get(`${API}/admin/compliance/program`, () => HttpResponse.json(program)),
      http.post(`${API}/admin/compliance/reviews`, async ({ request }) => {
        body = (await request.json()) as Record<string, unknown>;
        return HttpResponse.json({ ...program, nextReviewOn: body.nextReviewOn, reviews: [{ id: "r1", reviewedOn: body.reviewedOn, reviewerEmail: "arel@x.test", answers: body.answers, notes: body.notes, nextReviewOn: body.nextReviewOn }] });
      }),
    );
    const { user } = renderWithProviders(<ProgramPage />, { route: "/console/compliance/program", path: "/console/compliance/program", apex: true });
    await user.click(await screen.findByRole("button", { name: "Record a review" }));
    const form = screen.getByRole("form", { name: "Record a review" });
    await user.click(within(form).getByLabelText("The program still describes how we work."));
    await user.type(within(form).getByLabelText("Notes: what changed, and what to fix"), "Remove Seth from GitHub.");
    await user.click(within(form).getByRole("button", { name: "Record the review" }));
    expect(await screen.findByText("Review recorded.")).toBeInTheDocument();
    const today = todayInMassachusetts();
    expect(body).toEqual({ reviewedOn: today, nextReviewOn: oneYearAfter(today), answers: { program_text: true, access: false }, notes: "Remove Seth from GitHub." });
    expect(screen.queryByRole("form", { name: "Record a review" })).not.toBeInTheDocument();
    expect(screen.getByText("Open: Only people who need it have access.")).toBeInTheDocument();
    expect(screen.getByText("Remove Seth from GitHub.")).toBeInTheDocument();
  });
});

describe("evidence", () => {
  const entry = { id: "e1", requirement: "17.04(5)", title: "FileVault is on", notes: "", recordedOn: "2026-11-02", recordedByEmail: "arel@x.test", hasFile: true, filename: "filevault.pdf", sizeBytes: 12 };

  it("adds an entry with a file, links the file and deletes after a confirm (AC 7)", async () => {
    let rows: typeof entry[] = [];
    let sent = "";
    server.use(
      http.get(`${API}/admin/compliance/evidence`, () => HttpResponse.json(rows)),
      http.post(`${API}/admin/compliance/evidence`, async ({ request }) => {
        sent = await request.text(); // jsdom files do not survive formData() parsing here
        rows = [entry];
        return HttpResponse.json(entry);
      }),
      http.delete(`${API}/admin/compliance/evidence/e1`, () => {
        rows = [];
        return new HttpResponse(null, { status: 204 });
      }),
    );
    const { user } = renderWithProviders(<EvidencePage />, { route: "/console/compliance/evidence", path: "/console/compliance/evidence", apex: true });
    expect(await screen.findByText("No evidence yet. Add the first entry above.")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Add evidence" }));
    const form = screen.getByRole("form", { name: "Add evidence" });
    // The form says what is missing before it sends anything.
    await user.click(within(form).getByRole("button", { name: "Add the evidence" }));
    expect(within(form).getByText("Choose the requirement this evidence is for.")).toBeInTheDocument();
    await user.selectOptions(within(form).getByLabelText(/^Requirement/), "17.04(5)");
    await user.type(within(form).getByLabelText("Title"), "FileVault is on");
    await user.upload(within(form).getByLabelText(/^File/), new File(["%PDF-1.4"], "filevault.pdf", { type: "application/pdf" }));
    await user.click(within(form).getByRole("button", { name: "Add the evidence" }));
    expect(await screen.findByText("Evidence added.")).toBeInTheDocument();
    expect(sent).toMatch(/name="requirement"\r\n\r\n17\.04\(5\)/);
    // The file part is sent (this test environment renames a jsdom File to "blob").
    expect(sent).toMatch(/name="file"; filename="[^"]+"\r\nContent-Type: application\/pdf/);
    expect(screen.queryByRole("form", { name: "Add evidence" })).not.toBeInTheDocument();
    expect(await screen.findByRole("link", { name: "Open filevault.pdf" })).toHaveAttribute("href", "/api/v1/admin/compliance/evidence/e1/file");

    await user.click(screen.getByRole("button", { name: "Delete" }));
    await user.click(screen.getByRole("button", { name: "Delete it" }));
    expect(await screen.findByText("Evidence deleted.")).toBeInTheDocument();
    expect(await screen.findByText("No evidence yet. Add the first entry above.")).toBeInTheDocument();
  });

  it("shows the server's reason for a refused file", async () => {
    server.use(
      http.get(`${API}/admin/compliance/evidence`, () => HttpResponse.json([])),
      http.post(`${API}/admin/compliance/evidence`, () => HttpResponse.json({ message: "Upload a PDF, a PNG or JPEG image, or a text file.", field: "file" }, { status: 400 })),
    );
    const { user } = renderWithProviders(<EvidencePage />, { route: "/console/compliance/evidence", path: "/console/compliance/evidence", apex: true });
    await user.click(await screen.findByRole("button", { name: "Add evidence" }));
    const form = screen.getByRole("form", { name: "Add evidence" });
    await user.selectOptions(within(form).getByLabelText("Requirement"), "17.04(5)");
    await user.type(within(form).getByLabelText("Title"), "x");
    await user.click(within(form).getByRole("button", { name: "Add the evidence" }));
    expect(await screen.findAllByText("Upload a PDF, a PNG or JPEG image, or a text file.")).not.toHaveLength(0);
  });

  it("uploads multiple evidence files, lets you remove one before submit, and retains failed files on partial failure", async () => {
    const rows: typeof entry[] = [];
    let attempt = 0;
    server.use(
      http.get(`${API}/admin/compliance/evidence`, () => HttpResponse.json(rows)),
      http.post(`${API}/admin/compliance/evidence`, () => {
        attempt += 1;
        if (attempt === 2) {
          return HttpResponse.json({ message: "Upload a PDF, a PNG or JPEG image, or a text file.", field: "file" }, { status: 400 });
        }
        const created = {
          ...entry,
          id: `e-${rows.length + 1}`,
          title: "Security policies",
          filename: rows.length === 0 ? "first.pdf" : "second.pdf",
        };
        rows.push(created);
        return HttpResponse.json(created);
      }),
    );

    const { user } = renderWithProviders(<EvidencePage />, { route: "/console/compliance/evidence", path: "/console/compliance/evidence", apex: true });
    await user.click(await screen.findByRole("button", { name: "Add evidence" }));
    const form = screen.getByRole("form", { name: "Add evidence" });
    const fileInput = within(form).getByLabelText(/^Files/) as HTMLInputElement;
    expect(fileInput.multiple).toBe(true);

    await user.selectOptions(within(form).getByLabelText(/^Requirement/), "17.04(5)");
    await user.type(within(form).getByLabelText("Title"), "Security policies");

    const f1 = new File(["first-bytes"], "first.pdf", { type: "application/pdf" });
    const fDrop = new File(["drop-bytes"], "drop.pdf", { type: "application/pdf" });
    const fFail = new File(["fail-bytes"], "second.pdf", { type: "application/pdf" });
    await user.upload(fileInput, [f1, fDrop, fFail]);

    const selectedList = within(form).getByRole("list", { name: "Selected files" });
    expect(within(selectedList).getAllByRole("listitem")).toHaveLength(3);
    await user.click(within(selectedList).getByRole("button", { name: "Remove drop.pdf" }));
    expect(within(selectedList).getAllByRole("listitem")).toHaveLength(2);

    // First submit: first.pdf succeeds, second.pdf fails -> form stays open with only second.pdf remaining.
    await user.click(within(form).getByRole("button", { name: "Add the evidence" }));
    expect(await screen.findByText(/1 added, 1 failed/i)).toBeInTheDocument();
    expect(within(selectedList).getAllByRole("listitem")).toHaveLength(1);
    expect(within(selectedList).getByText("second.pdf")).toBeInTheDocument();
    expect(await screen.findByRole("link", { name: "Open first.pdf" })).toBeInTheDocument();

    // Retry submit: second.pdf now succeeds and closes the form.
    await user.click(within(form).getByRole("button", { name: "Add the evidence" }));
    expect(await screen.findByText("Evidence added.")).toBeInTheDocument();
    expect(screen.queryByRole("form", { name: "Add evidence" })).not.toBeInTheDocument();
    expect(await screen.findByRole("link", { name: "Open second.pdf" })).toBeInTheDocument();
  });

  it("handles network errors cleanly on multi-file and single-file evidence uploads", async () => {
    const rows: typeof entry[] = [];
    let attempt = 0;
    server.use(
      http.get(`${API}/admin/compliance/evidence`, () => HttpResponse.json(rows)),
      http.post(`${API}/admin/compliance/evidence`, () => {
        attempt += 1;
        if (attempt === 2) {
          return HttpResponse.error();
        }
        const created = {
          ...entry,
          id: `e-net-${rows.length + 1}`,
          title: "Network test",
          filename: "ok.pdf",
        };
        rows.push(created);
        return HttpResponse.json(created);
      }),
    );

    const { user } = renderWithProviders(<EvidencePage />, { route: "/console/compliance/evidence", path: "/console/compliance/evidence", apex: true });
    await user.click(await screen.findByRole("button", { name: "Add evidence" }));
    const form = screen.getByRole("form", { name: "Add evidence" });
    await user.selectOptions(within(form).getByLabelText(/^Requirement/), "17.04(5)");
    await user.type(within(form).getByLabelText("Title"), "Network test");

    const fileInput = within(form).getByLabelText(/^Files/) as HTMLInputElement;
    await user.upload(fileInput, [
      new File(["ok"], "ok.pdf", { type: "application/pdf" }),
      new File(["net"], "netfail.pdf", { type: "application/pdf" }),
    ]);

    await user.click(within(form).getByRole("button", { name: "Add the evidence" }));
    expect(await screen.findByText(/1 added, 1 failed/i)).toBeInTheDocument();
    const selectedList = within(form).getByRole("list", { name: "Selected files" });
    expect(within(selectedList).getAllByRole("listitem")).toHaveLength(1);
    expect(within(selectedList).getByText("netfail.pdf")).toBeInTheDocument();
    expect(within(form).getByText(/netfail\.pdf: The evidence could not be saved\. Try again\./i)).toBeInTheDocument();
    expect(await screen.findByRole("link", { name: "Open ok.pdf" })).toBeInTheDocument();

    // Single-file network error (only netfail.pdf remains in queue).
    attempt = 1; // next call becomes 2 -> HttpResponse.error()
    await user.click(within(form).getByRole("button", { name: "Add the evidence" }));
    expect(await screen.findByText("The evidence could not be saved. Try again.")).toBeInTheDocument();
    expect(within(form).getByRole("button", { name: "Add the evidence" })).toBeEnabled();
  });
});

describe("dates", () => {
  it("takes the next year's same day, and a leap day to March 1", () => {
    expect(oneYearAfter("2026-11-02")).toBe("2027-11-02");
    expect(oneYearAfter("2028-02-29")).toBe("2029-03-01");
  });
});

describe("compliance forms: the other paths", () => {
  const pete = { id: PETE, email: "pete@x.test", name: "Pete Whinn", status: "active", superUser: false, createdAt: "2026-01-01T00:00:00Z" };

  it("blocks from PierKeeper after a confirm, then unblocks", async () => {
    let current = { ...pete };
    server.use(
      http.get(`${API}/auth/me`, () => HttpResponse.json(ops)),
      http.get(`${API}/admin/platform/people`, () => HttpResponse.json(pageOf([current]))),
      http.put(`${API}/admin/platform/people/${PETE}/status`, async ({ request }) => {
        current = { ...current, status: ((await request.json()) as { status: string }).status };
        return HttpResponse.json(full(current));
      }),
    );
    const { user } = renderWithProviders(<PlatformPeople />, { route: "/console/platform/people", path: "/console/platform/people", apex: true });
    await user.click(await screen.findByRole("button", { name: "Pete Whinn" }));
    const panel = await screen.findByRole("region", { name: "Manage Pete Whinn" });
    await user.click(within(panel).getByRole("button", { name: "Block from PierKeeper" }));
    expect(within(panel).getByText(/cannot sign in at any municipality/)).toBeInTheDocument();
    await user.click(within(panel).getByRole("button", { name: "Cancel" }));
    await user.click(within(panel).getByRole("button", { name: "Block from PierKeeper" }));
    await user.click(within(within(panel).getByRole("group", { name: "Confirm" })).getByRole("button", { name: "Block from PierKeeper" }));
    expect(await screen.findByText("Pete Whinn is blocked from PierKeeper. They cannot sign in anywhere.")).toBeInTheDocument();
    const row = (await screen.findByRole("button", { name: "Pete Whinn" })).closest("tr")!;
    expect(await within(row).findByText("Blocked")).toBeInTheDocument();
    await user.click(within(row).getByRole("button", { name: "Pete Whinn" }));
    const reopenPanel = await screen.findByRole("region", { name: "Manage Pete Whinn" });
    expect(within(reopenPanel).queryByRole("button", { name: "Make super user" })).not.toBeInTheDocument();
    await user.click(within(reopenPanel).getByRole("button", { name: "Unblock" }));
    expect(await screen.findByText("Pete Whinn's account is active again.")).toBeInTheDocument();
  });

  it("says when no account matches", async () => {
    server.use(
      http.get(`${API}/auth/me`, () => HttpResponse.json(ops)),
      http.get(`${API}/admin/platform/people`, () => HttpResponse.json(pageOf([]))),
    );
    const { user } = renderWithProviders(<PlatformPeople />, { route: "/console/platform/people", path: "/console/platform/people", apex: true });
    expect(await screen.findByText("No account matches this filter.")).toBeInTheDocument();
    await user.type(screen.getByRole("searchbox", { name: "Email, name or phone" }), "nobody");
    expect(await screen.findByText("No account matches. The person must create an account first.")).toBeInTheDocument();
  });

  it("shows a review's field error, and Cancel closes the review form", async () => {
    const program = {
      legalEntity: "Town of Provincetown", legalConfirmedBy: "", legalNotes: "", backupContact: "", counselContact: "", municipalContacts: "", superUsers: [], reviews: [],
      reviewQuestions: [{ key: "program_text", text: "The program still describes how we work." }],
    };
    server.use(
      http.get(`${API}/admin/compliance/program`, () => HttpResponse.json(program)),
      http.post(`${API}/admin/compliance/reviews`, () => HttpResponse.json({ message: "Review the program at least once a year.", field: "nextReviewOn" }, { status: 400 })),
    );
    const { user } = renderWithProviders(<ProgramPage />, { route: "/console/compliance/program", path: "/console/compliance/program", apex: true });
    expect(await screen.findByText("No review recorded yet.")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Record a review" }));
    const form = screen.getByRole("form", { name: "Record a review" });
    await user.clear(within(form).getByLabelText(/^Reviewed on/));
    await user.type(within(form).getByLabelText(/^Reviewed on/), "2026-10-01");
    await user.click(within(form).getByRole("button", { name: "Record the review" }));
    expect(await screen.findAllByText("Review the program at least once a year.")).not.toHaveLength(0);
    await user.click(within(form).getByRole("button", { name: "Cancel" }));
    expect(screen.queryByRole("form", { name: "Record a review" })).not.toBeInTheDocument();
  });

  it("adds evidence with notes and a review date, and Cancel closes the form", async () => {
    let sent = "";
    server.use(
      http.get(`${API}/admin/compliance/evidence`, () => HttpResponse.json([])),
      http.post(`${API}/admin/compliance/evidence`, async ({ request }) => {
        sent = await request.text();
        return HttpResponse.json({ message: "The file is larger than 25 MB." }, { status: 413 });
      }),
    );
    const { user } = renderWithProviders(<EvidencePage />, { route: "/console/compliance/evidence", path: "/console/compliance/evidence", apex: true });
    await user.click(await screen.findByRole("button", { name: "Add evidence" }));
    let form = screen.getByRole("form", { name: "Add evidence" });
    await user.click(within(form).getByRole("button", { name: "Cancel" }));
    expect(screen.queryByRole("form", { name: "Add evidence" })).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Add evidence" }));
    form = screen.getByRole("form", { name: "Add evidence" });
    await user.selectOptions(within(form).getByLabelText("Requirement"), "17.03(2)(f)");
    await user.click(within(form).getByRole("button", { name: "Add the evidence" }));
    expect(within(form).getByText("Enter a title.")).toBeInTheDocument();
    await user.type(within(form).getByLabelText(/^Title/), "Railway DPA");
    await user.type(within(form).getByLabelText("Notes (optional)"), "Signed by DocuSign.");
    await user.clear(within(form).getByLabelText("Date of the evidence"));
    await user.type(within(form).getByLabelText("Date of the evidence"), "2026-11-01");
    await user.type(within(form).getByLabelText("Review again by (optional)"), "2027-11-01");
    await user.click(within(form).getByRole("button", { name: "Add the evidence" }));
    expect(await screen.findByText("The file is larger than 25 MB.")).toBeInTheDocument();
    expect(sent).toMatch(/name="nextReviewOn"\r\n\r\n2027-11-01/);
    expect(sent).toMatch(/name="notes"\r\n\r\nSigned by DocuSign\./);
  });
});

describe("program: legal applicability and incident contacts", () => {
  it("autosaves the lawyer's confirmation and the contacts, and blocks missing lawyer name", async () => {
    const program = {
      legalEntity: "Town of Provincetown", legalConfirmedBy: "", legalNotes: "", backupContact: "", counselContact: "", municipalContacts: "",
      superUsers: [], reviewQuestions: [], reviews: [],
    };
    const saves: Record<string, unknown>[] = [];
    server.use(
      http.get(`${API}/admin/compliance/program`, () => HttpResponse.json(program)),
      http.put(`${API}/admin/compliance/program`, async ({ request }) => {
        const body = (await request.json()) as Record<string, unknown>;
        saves.push(body);
        return HttpResponse.json({ ...program, ...body });
      }),
    );
    const { user } = renderWithProviders(<ProgramPage />, { route: "/console/compliance/program", path: "/console/compliance/program", apex: true });
    const confirmedOn = await screen.findByLabelText("Confirmed on");
    await user.type(confirmedOn, "2026-11-01");
    fireEvent.blur(confirmedOn);
    expect(screen.getByText("Name the lawyer or firm who confirmed it.")).toBeInTheDocument();
    expect(saves).toHaveLength(0);

    await user.type(screen.getByLabelText(/^Confirmed by \(lawyer or firm\)/), "Firm LLP");
    await user.type(screen.getByLabelText("What applies, and the data it covers"), "Applies: license scans.");
    await user.type(screen.getByLabelText("How to reach the backup (phone, email)"), "Pete: 555-0100");
    await user.type(screen.getByLabelText("The lawyer (name, phone, email)"), "Firm LLP: 555-0101");
    const municipal = screen.getByLabelText("Each municipality's security contact");
    await user.type(municipal, "Provincetown: the harbormaster");
    fireEvent.blur(municipal);
    const form = screen.getByRole("form", { name: "Security program" });
    await waitFor(() => expect(within(form).getByText("Saved ✓")).toBeInTheDocument());
    expect(saves.at(-1)).toMatchObject({ legalConfirmedBy: "Firm LLP", legalConfirmedOn: "2026-11-01", legalNotes: "Applies: license scans.",
      backupContact: "Pete: 555-0100", counselContact: "Firm LLP: 555-0101", municipalContacts: "Provincetown: the harbormaster" });
  });

  it("renders Program and Evidence pages with Tideline surfaces, mono dates, and Chart magenta primary actions at 1440 px and 390 px", async () => {
    server.use(
      http.get(`${API}/admin/compliance/program`, () => HttpResponse.json({
        legalEntity: "Town of Provincetown", emailsEnabled: false,
        adoptedOn: "2026-11-02", adoptedBy: { id: OPS, name: "Arel English", email: "arel@x.test" },
        legalConfirmedBy: "", legalNotes: "", backupContact: "", counselContact: "", municipalContacts: "",
        superUsers: [{ id: OPS, name: "Arel English", email: "arel@x.test" }],
        reviewQuestions: [],
        reviews: [{ id: "r1", reviewedOn: "2026-11-02", reviewerEmail: "arel@x.test", answers: {}, notes: "All clear.", nextReviewOn: "2027-11-02" }],
      })),
      http.get(`${API}/admin/compliance/evidence`, () => HttpResponse.json([
        { id: "e1", requirement: "17.04(5)", title: "FileVault active", notes: "Checked", recordedOn: "2026-11-02", recordedByEmail: "arel@x.test", nextReviewOn: "2027-11-02", hasFile: true, filename: "fv.pdf", sizeBytes: 10 },
      ])),
    );

    for (const width of [1440, 390]) {
      setViewportWidth(width);
      const { container, unmount } = renderWithProviders(<ProgramPage />, { route: "/console/compliance/program", path: "/console/compliance/program", apex: true });
      expect(await screen.findByLabelText("Legal entity that operates PierKeeper")).toBeInTheDocument();
      expect(container.querySelector(".tideline-surface.tideline-type")).not.toBeNull();
      expect(screen.getByRole("button", { name: "Turn on the emails" })).toHaveClass("bg-tideline-magenta!");
      expect(screen.getByRole("button", { name: "Record a review" })).toHaveClass("bg-tideline-magenta!");
      expect(screen.getAllByText("November 2, 2026")[0]).toHaveClass("tideline-mono", "tideline-tabular");
      unmount();

      const ev = renderWithProviders(<EvidencePage />, { route: "/console/compliance/evidence", path: "/console/compliance/evidence", apex: true });
      expect(await screen.findByText("FileVault active")).toBeInTheDocument();
      expect(ev.container.querySelector(".tideline-surface.tideline-type")).not.toBeNull();
      expect(screen.getByRole("button", { name: "Add evidence" })).toHaveClass("bg-tideline-magenta!");
      expect(screen.getByRole("link", { name: "Open fv.pdf" })).toHaveClass("tideline-mono");
      ev.unmount();
    }
  });
});
