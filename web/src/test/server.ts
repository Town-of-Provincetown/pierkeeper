import { http, HttpResponse } from "msw";
import { setupServer } from "msw/node";
import type { Tenant, components } from "@harbor/core";
import { testState } from "./testState";
import { currentBasePath } from "../tenant/context";

// The identity shape returned by GET /auth/me (matches AuthProvider's Me).
type Me = components["schemas"]["Me"];

// The API clients (web/src/auth/csrf.ts, clientFor) talk to the town's
// relative base ("/provincetown/api/v1"; jsdom runs at /provincetown/). Under jsdom the
// test setup resolves relative request URLs against window.location.origin, so handlers
// are registered absolutely against the same origin and base to match unambiguously.
const API = `${
  typeof window !== "undefined" ? window.location.origin : "http://localhost"
}${currentBasePath()}/api/v1`;

// ── Default fixtures ───────────────────────────────────────────────────────
// A municipality (tenant host) context: GET /tenant returns a resolved tenant
// with a brand color, matching the components.schemas.Tenant shape.
export const defaultTenant: Tenant = {
  slug: "provincetown",
  name: "Provincetown Harbor",
  theme: { primaryColor: "#0ea5e9" },
};

// A signed-in tenant admin is the useful default so admin pages render. Matches
// components.schemas.Me. Override per-test with server.use(...) for logged-out.
export const defaultMe: Me = {
  id: "00000000-0000-0000-0000-000000000001",
  email: "admin@provincetown.example",
  role: "admin",
  realm: "tenant",
  displayName: "Test Admin",
  emailVerified: true,
  isPlatformAdmin: false,
  features: { insuranceExtraction: false },
};

// ── Default handlers ───────────────────────────────────────────────────────
// Only the two mount-time calls (GET /tenant, GET /auth/me) + the lazy CSRF
// token fetch. Everything else must be supplied per-test (unhandled → error).
export const handlers = [
  http.head("*/tiles/protomaps-new-england.pmtiles", () => new HttpResponse(null, { status: 200 })),
  http.get("*/api/v1/towns", () => HttpResponse.json({ type: "FeatureCollection", features: [] })),
  http.get("*/api/v1/chart/search", () => HttpResponse.json({ harbors: [], moorings: [] })),
  http.get("*/api/v1/search", () =>
    HttpResponse.json({ people: [], vessels: [], moorings: [], slips: [], permits: [] }),
  ),
  // A text box with "@" names reads them at its first focus.
  http.get("*/api/v1/admin/record-mentions", () => HttpResponse.json([])),
  http.get("*/api/v1/towns/:geoid/facts", () =>
    HttpResponse.json({
      isCustomer: false,
      checkedAt: null,
      moorings: [],
      slips: [],
      transient: [],
      launchRamp: [],
      office: [],
      links: [],
    }),
  ),
  http.get(`${API}/auth/test-login`, () => HttpResponse.json({ enabled: false, unlocked: false })),
  http.get(`${API}/admin/inventory`, () => HttpResponse.json([])),
  http.get(`${API}/tenant`, () => HttpResponse.json(defaultTenant)),
  http.get(`${API}/auth/me`, () => HttpResponse.json(defaultMe)),
  http.get(`${API}/me/two-factor`, () =>
    HttpResponse.json({ factors: [], recoveryCodesLeft: 0, sessionStrength: "none", recentCheck: true, checkMethods: [] }),
  ),
  http.get(`${API}/auth/emails`, () =>
    HttpResponse.json({
      emails: [
        {
          id: "00000000-0000-0000-0000-000000000010",
          email: defaultMe.email,
          isPrimary: true,
          verified: true,
          verifiedAt: "2026-01-01T00:00:00Z",
        },
      ],
    }),
  ),
  http.get(`${API}/auth/csrf`, () => HttpResponse.json({ token: "test-csrf" })),
  // AdminHarbor loads the sonar survey on mount (fire-and-forget). A benign "none" default
  // lives in the global set (survives resetHandlers) so a late mount-fetch can't race teardown
  // into an onUnhandledRequest error; tests that exercise sonar override per-test.
  http.get(`${API}/admin/sonar-survey`, () => new HttpResponse(null, { status: 404 })),
  // Many pages read the harbor (useMapData) for a map a test does not look at. A 404 by default
  // keeps the map unmounted (it waits for the data); tests that exercise a map supply /map.
  http.get(`${API}/map`, () => new HttpResponse(null, { status: 404 })),
  // The admin person page reads an admin member's permissions on mount (fire-and-forget).
  // Benign default: no permissions; tests that exercise them override per-test.
  http.get(`${API}/admin/users/:id/permissions`, () =>
    HttpResponse.json({ role: "admin", permissions: [] }),
  ),
  // The platform console reads the towns where the super user has an admin grant (quick links).
  // Benign default: none; tests that exercise the links override per-test.
  http.get(`${API}/auth/memberships`, () =>
    HttpResponse.json({ identity: { displayName: "", email: "" }, municipalities: [], isPlatformAdmin: true }),
  ),
  // The users list reads the role catalog on mount (fire-and-forget): the real two roles.
  http.get(`${API}/admin/roles`, () =>
    HttpResponse.json([
      { key: "user", label: "Customer", description: "A resident or visitor." },
      { key: "admin", label: "Admin", description: "Works for the municipality." },
    ]),
  ),
  // Likewise the async sonar-ingest job poll on mount: default "no job" (404).
  http.get(`${API}/admin/sonar-survey/job`, () => new HttpResponse(null, { status: 404 })),
  http.get(`${API}/admin/structures`, () => HttpResponse.json([])),
  http.get(`${API}/admin/patons`, () => HttpResponse.json([])),
  http.get(`${API}/admin/patons/:id/photos`, () => HttpResponse.json([])),
  http.get(`${API}/admin/depth-survey/archived`, () => HttpResponse.json([])),
  http.get(`${API}/admin/sonar-survey/archived`, () => HttpResponse.json([])),
  http.get(`${API}/admin/survey-layers/archived`, () => HttpResponse.json([])),
  http.get(`${API}/admin/catalog-layers`, () => HttpResponse.json([])),
  // PermitRecord loads the correspondence thread whenever a record has a linked application.
  // Several tests assert on something else and finish while that fetch is still in flight,
  // so it lands after afterEach has reset the handlers and the "error" strategy turns it
  // into an unhandled rejection that fails the WHOLE run — blamed on whichever test was
  // unlucky enough to be running. An empty thread in the global set (which survives
  // resetHandlers) ends that class of failure; tests that exercise messages override it.
  http.get(`${API}/applications/:id/messages`, () => HttpResponse.json([])),
  // The admin record page re-reads its record after every action. A test that ends right
  // after an action would otherwise leave that read unhandled. Tests that need a record
  // register their own handler, which takes precedence.
  http.get(`${API}/permits/view/:key`, () => new HttpResponse(null, { status: 404 })),
  // The notification bells read on every page the layout frames, and the record page marks its
  // thread read when it opens. Empty/benign defaults, for the same reason as above; the bell's
  // own tests override them.
  http.get(`${API}/me/action-items`, () => HttpResponse.json({ items: [], count: 0 })),
  http.get(`${API}/admin/action-items`, () => HttpResponse.json({ items: [], count: 0 })),
  http.post(`${API}/applications/:id/read`, () => new HttpResponse(null, { status: 204 })),
  http.post(`${API}/admin/applications/:id/read`, () => new HttpResponse(null, { status: 204 })),
  http.post("*/api/v1/documents/:id/check", () =>
    HttpResponse.json({ status: "skipped", warnings: [], suggestions: [] }),
  ),
  // The person page reads one customer's applications, permits and invoices. Empty by default;
  // the console and person-page tests register their own lists.
  http.get(`${API}/admin/applications`, () => HttpResponse.json([])),
  http.get(`${API}/admin/permits`, () => HttpResponse.json([])),
  http.get(`${API}/admin/permits/directory`, () =>
    HttpResponse.json({
      items: [],
      meta: {
        page: 1,
        pageSize: 25,
        total: 0,
        from: 0,
        to: 0,
        view: "needs_action",
        sort: "createdAt",
        dir: "desc",
        viewCounts: {
          needs_action: 0,
          payment_due: 0,
          active: 0,
          ending_soon: 0,
          all: 0,
        },
      },
      filterOptions: {
        permitTypes: [],
        years: [],
      },
    }),
  ),
  http.get(`${API}/admin/invoices`, () => HttpResponse.json([])),
  // The harbor map reads what is available for its inventory layers. Empty by default; the
  // What's available page tests register their own trees.
  http.get(`${API}/inventory/available`, () => HttpResponse.json([])),
  // The person page reads the customer's account (admin) or the person's own account purchases.
  // Nothing on account by default; the sales tests register their own.
  http.get(`${API}/admin/users/:id/account`, () =>
    HttpResponse.json({ allowed: false, limitCents: null, unbilledCents: 0, unbilledCount: 0, unpaidCents: 0, lines: [] }),
  ),
  // The shared Logbook reads the feed and category counts. Empty by default;
  // page integration tests register their rows.
  http.get(`${API}/admin/activity`, () =>
    HttpResponse.json({ items: [], latestRecordedAt: new Date().toISOString() }),
  ),
  http.get(`${API}/admin/activity/counts`, () => HttpResponse.json({ counts: {} })),
  http.get(`${API}/admin/activity/vessels`, () => HttpResponse.json([])),
  http.get(`${API}/admin/log-entries`, () => HttpResponse.json([])),
  http.get(`${API}/admin/incidents`, () => HttpResponse.json([])),
  http.get(`${API}/admin/incidents/shared`, () => HttpResponse.json([])),
  http.get(`${API}/admin/incidents/share-targets`, () => HttpResponse.json([])),
  // PersonComposer reads available messaging channels when the admin has messages.send.
  // Default: email + in_app available, sms not set up yet.
  http.get(`${API}/admin/messages/channels`, () =>
    HttpResponse.json([
      { key: "email", label: "Email", available: true, description: "Sent to the person's email address." },
      { key: "in_app", label: "In the app", available: true, description: "Shown under the bell and in Messages when they sign in." },
      { key: "sms", label: "Text message", available: false, description: "Sent to the phone number in the person's profile." },
    ]),
  ),
  // The vessel page reads the vessel's conversation and timeline and marks the thread read.
  http.get(`${API}/vessel-types`, () => HttpResponse.json([])),
  http.get(`${API}/admin/mooring-field-definitions`, () => HttpResponse.json([])),
  http.get(`${API}/admin/moorings/:id/inspections`, ({ params }) =>
    HttpResponse.json({
      summary: {
        mooringId: String(params.id),
        intervalMonths: 12,
        status: "uninspected",
        passed: false,
        compliant: false,
        overdue: true,
        nextDueAt: null,
        latest: null,
      },
      inspections: [],
    }),
  ),
  http.get(`${API}/admin/moorings/:id/tenures`, ({ params }) =>
    HttpResponse.json({ mooringId: String(params.id), current: null, history: [] }),
  ),
  http.get(`${API}/admin/moorings/:id/position-checks`, () => HttpResponse.json([])),
  http.get(`${API}/admin/table-preferences`, () => HttpResponse.json({ items: [] })),
  http.get(`${API}/admin/users`, () => HttpResponse.json([])),
  http.get(`${API}/admin/vessels`, () => HttpResponse.json([])),
  http.get(`${API}/admin/vessels/directory`, () =>
    HttpResponse.json({
      items: [],
      meta: {
        page: 1,
        pageSize: 25,
        total: 0,
        from: 0,
        to: 0,
        view: "all",
        sort: "name",
        dir: "asc",
        viewCounts: { all: 0, on_location: 0, insurance_needed: 0, removed: 0 },
      },
    }),
  ),
  http.get(`${API}/admin/moorings/directory`, () =>
    HttpResponse.json({
      items: [],
      useClasses: [],
      meta: {
        page: 1,
        pageSize: 25,
        total: 0,
        from: 0,
        to: 0,
        view: "all",
        sort: "label",
        dir: "asc",
        viewCounts: { all: 0, assigned: 0, available: 0, inspection_due: 0, off_position: 0 },
      },
    }),
  ),
  http.get(`${API}/admin/moorings/directory/map`, () =>
    HttpResponse.json({
      type: "FeatureCollection",
      features: [],
      total: 0,
      cap: 1000,
      truncated: false,
    }),
  ),
  http.get(`${API}/admin/inventory/:rootId/records`, ({ params }) =>
    HttpResponse.json({
      root: { id: String(params.rootId), name: "", slug: "", active: true },
      traitDefs: [],
      sites: [],
      permitTypes: [],
      items: [],
      meta: {
        page: 1,
        pageSize: 25,
        total: 0,
        from: 0,
        to: 0,
        view: "all",
        sort: "place",
        dir: "asc",
        viewCounts: { all: 0, open: 0, shared: 0, retired: 0 },
      },
    }),
  ),
  http.get(`${API}/admin/inventory/nodes/:id/detail`, () => new HttpResponse(null, { status: 404 })),
  http.get(`${API}/admin/waitlist/directory`, () =>
    HttpResponse.json({
      queues: [],
      publicEnabled: false,
      items: [],
      meta: {
        page: 1,
        pageSize: 25,
        total: 0,
        from: 0,
        to: 0,
        view: "all",
        sort: "rank",
        dir: "asc",
        viewCounts: { all: 0, waitlisted: 0, offered: 0 },
      },
    }),
  ),
  http.get(`${API}/admin/users/:id/profile`, () => HttpResponse.json({ fields: [], values: {} })),
  // An empty thread the viewer may write in by default; the vessel tests register their own.
  ...(["vessels", "admin/vessels"] as const).flatMap((base) => [
    http.get(`${API}/${base}/:id/messages`, ({ params }) =>
      HttpResponse.json({
        id: null, vesselId: String(params.id), vesselName: "", ownerMemberId: null, ownerName: "",
        removedAt: null, awaitingOwner: false, readAt: null, canSend: true, cannotSendReason: null, messages: [],
      }),
    ),
    http.get(`${API}/${base}/:id/timeline`, () => HttpResponse.json([])),
    http.get(`${API}/${base}/:id/records`, () => HttpResponse.json([])),
    http.post(`${API}/${base}/:id/messages/read`, () => new HttpResponse(null, { status: 204 })),
  ]),
  http.get("*/api/v1/admin/vessels/:id/tender-links", ({ params }) =>
    HttpResponse.json({ vesselId: String(params.id), tenders: [], parentVessels: [] }),
  ),
  // The inboxes and the unread counts behind the Messages menu items. Empty by default.
  http.get(`${API}/me/inbox`, () => HttpResponse.json({ items: [] })),
  http.get(`${API}/admin/inbox`, () => HttpResponse.json({ items: [] })),
  http.get(`${API}/me/inbox/count`, () => HttpResponse.json({ unread: 0, capped: false })),
  http.get(`${API}/admin/inbox/count`, () => HttpResponse.json({ unread: 0, capped: false })),
  http.get(`${API}/me/account`, () =>
    HttpResponse.json({ dueCents: 0, openInvoiceCount: 0, unbilledCents: 0, unbilledCount: 0, accountAllowed: false, limitCents: null, lines: [] }),
  ),
  // Late, fire-and-forget reads that a page can still send while a test tears down (the
  // admin bar's badge counts, a vessel page's photo list). Without a global default, MSW's
  // "error" strategy turns that late request into an unhandled error that fails the whole
  // CI run even though every test passed. Tests that check these register their own.
  http.get(`${API}/admin/applications/open-count`, () => HttpResponse.json({ count: 0 })),
  http.get(`${API}/admin/permits/pending-count`, () => HttpResponse.json({ count: 0 })),
  http.get(`${API}/admin/vessels/:id/photos`, () => HttpResponse.json([])),
  http.get(`${API}/admin/moorings/:id/photos`, () => HttpResponse.json([])),
  http.get(`${API}/admin/inventory`, () => HttpResponse.json([])),
  http.get(`${API}/vessels/:id/photos`, () => HttpResponse.json([])),
  http.get(`${API}/moorings/:id/photos`, () => HttpResponse.json([])),
  // DocumentsBox reads authorized evidence for a person or vessel. Empty by default;
  // DocumentsBox, VesselPage, and PersonPage tests override with fixtures or errors.
  http.get("*/api/v1/documents/mine", () => HttpResponse.json([])),
  http.get("*/api/v1/admin/users/:id/documents", () => HttpResponse.json([])),
  http.get("*/api/v1/admin/vessels/:id/documents", () => HttpResponse.json([])),
  // The apply form reads the products sold online. None by default; the shop tests register theirs.
  http.get(`${API}/shop/products`, () => HttpResponse.json([])),
  // TrackerList reads the launch summary strip on mount. Benign empty chart default so
  // unrelated tracker tests never hit the catch-all while tearing down.
  http.get("*/api/v1/admin/tracker/charts", () =>
    HttpResponse.json({
      asOfDate: "2026-12-08",
      generatedAt: "2026-12-08T12:00:00Z",
      range: "90d",
      scope: "P1",
      keepEffectivePriority: true,
      burnup: {
        series: [{ date: "2026-12-08", scope: 0, reviewPlus: 0, done: 0 }],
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
      columnAging: {
        columns: [
          "backlog",
          "ready",
          "in_progress",
          "in_review",
          "done",
        ].map((column) => ({ column, count: 0, medianDays: 0, oldestDays: 0, oldestItems: [] })),
        done14d: { column: "done", count: 0, medianDays: 0, oldestDays: 0, oldestItems: [] },
      },
      cumulativeFlow: [
        {
          date: "2026-12-08",
          backlog: 0,
          ready: 0,
          inProgress: 0,
          inReview: 0,
          done: 0,
          doneInRange: 0,
        },
      ],
    }),
  ),
  // LAST: the catch-all, so that NO request in a test ever reaches the real network. In MSW 2
  // a handler that matches and returns nothing sends the request on to the network, and the
  // network failure then lands at random (a late read crossing into the next test). So it
  // always answers: during a test with a 500 that names the missing handler (the page shows
  // an error, and the test's own assertions fail), after a test with a 503 (testState).
  http.all("*", ({ request }) =>
    testState.running
      ? HttpResponse.json(
          { message: `No test handler for ${request.method} ${new URL(request.url).pathname}` },
          { status: 500 },
        )
      : HttpResponse.json({ message: "late request after its test ended" }, { status: 503 }),
  ),
];

// An unknown town: the real server answers GET /tenant with 404 and no body, and
// TenantThemeProvider shows "No such municipality". The root context needs no handler:
// renderWithProviders { apex: true } sends no GET /tenant.
export const apexTenantHandler = http.get(`${API}/tenant`, () =>
  new HttpResponse(null, { status: 404 }),
);

// A logged-out identity: the real server returns 401; AuthProvider treats any
// non-200 as logged-out. Handy for tests that need an anonymous visitor.
export const loggedOutMeHandler = http.get(`${API}/auth/me`, () =>
  new HttpResponse(null, { status: 401 }),
);

export const server = setupServer(...handlers);
