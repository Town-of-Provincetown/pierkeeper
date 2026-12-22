import { expect, test as base, type Page, type Route } from "@playwright/test";
import { emulateAccessibilityMedia } from "./helpers";
import {
  IDS,
  START_VIEW,
  buildMapData,
  buildMe,
  buildMemberships,
  buildMooringsDirectoryPage,
  buildTownCollection,
  createMockState,
  validateMooringPoint,
  type MockState,
  type PersonaName,
} from "./mockData";
import { PNG_1X1_TRANSPARENT, installAssetStubs } from "./pmtilesStub";

export interface ConsoleAppOptions {
  persona: PersonaName;
  envBanner: boolean;
  reducedTransparency: "reduce" | "no-preference" | null;
}

export interface ConsoleAppHandle {
  state: MockState;
  pageErrors: string[];
  consoleErrors: string[];
  unhandledApiRequests: string[];
  setPersona: (persona: PersonaName) => void;
  allowExpectedHttpError: (status: number, urlSubstring: string) => void;
  gotoTown: (subPath?: string) => Promise<void>;
  gotoApex: (subPath?: string) => Promise<void>;
}

interface HttpErrorTracker {
  expectedExact: Array<{ url: string; status: number }>;
  expectedRules: Array<{ status: number; urlSubstring: string }>;
}

function json(route: Route, body: unknown, status = 200): Promise<void> {
  return route.fulfill({
    status,
    contentType: "application/json",
    body: JSON.stringify(body),
  });
}

function empty(route: Route, status = 204): Promise<void> {
  return route.fulfill({ status, body: Buffer.alloc(0) });
}

function fulfillExpected4xx(
  route: Route,
  tracker: HttpErrorTracker,
  status: number,
  body?: unknown,
): Promise<void> {
  tracker.expectedExact.push({ url: route.request().url(), status });
  return body === undefined ? empty(route, status) : json(route, body, status);
}

function injectEnvBannerHtml(html: string): string {
  const name = "Staging";
  const color = "#1d4ed8";
  const headInject =
    `<meta name="site" content="${name}">` +
    `<link rel="icon" type="image/svg+xml" href="data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 32 32'%3E%3Crect width='32' height='32' rx='7' fill='%23${color.slice(1)}'/%3E%3Ctext x='16' y='24' text-anchor='middle' font-size='24' fill='white'%3E${name[0]}%3C/text%3E%3C/svg%3E"></head>`;
  let out = html.replace("</head>", headInject).replace("<title>", `<title>[${name}] `);
  const bar =
    `<style>:root{--env-banner-h:22px}</style>` +
    `<div role="note" style="display:block;position:relative;z-index:2147483647;` +
    `background:${color};color:#fff;font:700 clamp(9px,2.2vw,12px)/22px system-ui,sans-serif;` +
    `height:22px;text-align:center;letter-spacing:.01em">STAGING — E2E TEST</div>`;
  const bodyMatch = /<body[^>]*>/i.exec(out);
  if (bodyMatch) {
    const idx = bodyMatch.index + bodyMatch[0].length;
    out = out.slice(0, idx) + bar + out.slice(idx);
  } else {
    out = out.replace('<div id="root">', `${bar}<div id="root">`);
  }
  return out;
}

function parseJsonBody(route: Route): Record<string, unknown> {
  try {
    const raw = route.request().postData();
    return raw ? (JSON.parse(raw) as Record<string, unknown>) : {};
  } catch {
    return {};
  }
}

async function dispatchApiRoute(
  route: Route,
  state: MockState,
  tracker: HttpErrorTracker,
): Promise<void> {
  const req = route.request();
  const method = req.method().toUpperCase();
  const url = new URL(req.url());
  const match = /^(?:\/([a-z0-9-]+))?\/api\/v1(\/.*)$/.exec(url.pathname);
  if (!match) {
    state.unhandledApiRequests.push(`${method} ${url.pathname}`);
    await json(route, { message: `Unexpected API path: ${url.pathname}` }, 500);
    return;
  }

  const slug = match[1] ?? null;
  const apiPath = match[2];
  const query = url.searchParams;

  // Map raster tiles (also handled by pmtilesStub, included here for safety)
  if (apiPath.startsWith("/map/depth-tiles/") || apiPath.startsWith("/map/sonar-tiles/")) {
    await route.fulfill({ status: 200, contentType: "image/png", body: PNG_1X1_TRANSPARENT });
    return;
  }

  // Telemetry & feedback
  if (method === "POST" && (apiPath === "/client-errors" || apiPath === "/feedback")) {
    await empty(route, 204);
    return;
  }

  // Tenant & Auth
  if (method === "GET" && apiPath === "/tenant") {
    if (slug === state.tenant.slug) {
      await json(route, state.tenant);
    } else {
      const muni = state.municipalities.find((x) => x.slug === slug);
      if (muni) {
        await json(route, {
          slug: String(muni.slug),
          name: String(muni.name),
          theme: {
            primaryColor: String(muni.primaryColor ?? "#0ea5e9"),
            logoUrl: (muni.logoUrl as string | null) ?? null,
          },
          tier: "standard",
          transactionFeeCents: Number(muni.transactionFeeCents ?? 0),
          features: (muni.features as MockState["tenant"]["features"]) ?? state.tenant.features,
        });
      } else {
        await empty(route, 404);
      }
    }
    return;
  }

  if (method === "GET" && apiPath === "/auth/me") {
    const me = buildMe(state, slug);
    if (!me) {
      await fulfillExpected4xx(route, tracker, 401);
      return;
    }
    await json(route, me);
    return;
  }

  if (method === "GET" && apiPath === "/auth/csrf") {
    await json(route, { token: "console-v2-e2e-csrf" });
    return;
  }

  if (method === "GET" && apiPath === "/auth/memberships") {
    await json(route, buildMemberships(state));
    return;
  }

  if (method === "GET" && apiPath === "/auth/test-login") {
    await json(route, { enabled: false, unlocked: false });
    return;
  }

  if (method === "POST" && apiPath === "/auth/logout") {
    state.persona = "visitor";
    await empty(route, 204);
    return;
  }

  if (method === "POST" && apiPath === "/auth/impersonation/stop") {
    state.persona = "super";
    await json(route, buildMe(state, slug));
    return;
  }

  if (method === "GET" && apiPath === "/me/two-factor") {
    await json(route, {
      factors: [],
      recoveryCodesLeft: 0,
      sessionStrength: "none",
      requiredStrength: "none",
      recentCheck: true,
      checkMethods: [],
    });
    return;
  }

  // Towns
  if (method === "GET" && apiPath === "/towns") {
    await json(route, buildTownCollection(state, false));
    return;
  }

  if (method === "GET" && apiPath === "/admin/towns/geojson") {
    await json(route, buildTownCollection(state, true));
    return;
  }

  let m = /^\/towns\/([^/]+)\/facts$/.exec(apiPath);
  if (method === "GET" && m) {
    await json(route, {
      isCustomer: m[1] === "2500155500",
      checkedAt: "2026-12-01T00:00:00Z",
      moorings: [],
      slips: [],
      transient: [],
      launchRamp: [],
      office: [],
      links: [],
    });
    return;
  }

  m = /^\/admin\/towns\/([^/]+)\/hidden$/.exec(apiPath);
  if (method === "PUT" && m) {
    const body = parseJsonBody(route);
    state.townHidden[m[1]] = Boolean(body.hidden);
    await json(route, { geoid: m[1], hidden: state.townHidden[m[1]] });
    return;
  }

  m = /^\/admin\/towns\/([^/]+)\/website$/.exec(apiPath);
  if (method === "PUT" && m) {
    const body = parseJsonBody(route);
    state.townWebsite[m[1]] = String(body.website ?? "");
    await json(route, { geoid: m[1], website: state.townWebsite[m[1]] });
    return;
  }

  // Personal / Resident Shell & Quick Apply
  if (method === "GET" && apiPath === "/me/account") {
    await json(route, {
      dueCents: 0,
      openInvoiceCount: 0,
      unbilledCents: 0,
      unbilledCount: 0,
      accountAllowed: true,
      limitCents: 100000,
      lines: [],
    });
    return;
  }
  if (method === "GET" && apiPath === "/me/inbox") {
    await json(route, { items: [] });
    return;
  }
  if (method === "GET" && apiPath === "/me/inbox/count") {
    await json(route, { unread: 0, capped: false });
    return;
  }
  if (method === "GET" && apiPath === "/me/action-items") {
    await json(route, { items: [], count: 0 });
    return;
  }
  if (method === "GET" && apiPath === "/auth/emails") {
    const me = buildMe(state, slug);
    await json(route, {
      emails: me
        ? [
            {
              id: "email-primary-1",
              email: String(me.email ?? "jane@example.com"),
              isPrimary: true,
              verified: true,
              verifiedAt: "2026-01-01T00:00:00Z",
            },
          ]
        : [],
    });
    return;
  }
  if (method === "GET" && apiPath === "/me/office-thread") {
    const me = buildMe(state, slug);
    const uid = String(me?.id ?? IDS.userJane);
    const existing = state.officeThreads[uid] ?? {
      id: null,
      userId: uid,
      personName: String(me?.displayName ?? "Resident"),
      personEmail: String(me?.email ?? ""),
      awaitingPerson: false,
      readAt: null,
      canSend: true,
      cannotSendReason: null,
      messages: [],
    };
    state.officeThreads[uid] = existing;
    await json(route, existing);
    return;
  }
  if (method === "POST" && apiPath === "/me/office-thread/messages") {
    const me = buildMe(state, slug);
    const uid = String(me?.id ?? IDS.userJane);
    const body = parseJsonBody(route);
    const thread =
      state.officeThreads[uid] ??
      (state.officeThreads[uid] = {
        id: `thread-${uid}`,
        userId: uid,
        personName: String(me?.displayName ?? "Resident"),
        personEmail: String(me?.email ?? ""),
        awaitingPerson: false,
        readAt: null,
        canSend: true,
        cannotSendReason: null,
        messages: [],
      });
    const msg = {
      id: `omsg-${Date.now()}`,
      authorRole: "person",
      authorUserId: uid,
      authorName: String(me?.displayName ?? "Resident"),
      body: String(body.body ?? ""),
      asksReply: false,
      createdAt: new Date().toISOString(),
      unread: false,
    };
    if (Array.isArray(thread.messages)) thread.messages.push(msg);
    thread.awaitingPerson = false;
    await json(route, msg, 201);
    return;
  }
  if (method === "POST" && apiPath === "/me/office-thread/read") {
    const me = buildMe(state, slug);
    const uid = String(me?.id ?? IDS.userJane);
    const thread = state.officeThreads[uid];
    if (thread) thread.readAt = new Date().toISOString();
    await empty(route, 204);
    return;
  }
  if (method === "GET" && apiPath === "/me/messages") {
    await json(route, state.meMessages);
    return;
  }
  if (method === "GET" && apiPath === "/me/profile") {
    const me = buildMe(state, slug);
    const uid = String(me?.id ?? IDS.userJane);
    await json(route, {
      fields: state.profileFields,
      values: state.userProfiles[uid] ?? { full_address: "260 Commercial St, Provincetown, MA" },
    });
    return;
  }
  if (method === "PUT" && apiPath === "/me/profile") {
    const me = buildMe(state, slug);
    const uid = String(me?.id ?? IDS.userJane);
    const body = parseJsonBody(route);
    const incoming = (body.values && typeof body.values === "object" ? body.values : body) as Record<string, unknown>;
    state.userProfiles[uid] = { ...(state.userProfiles[uid] ?? {}), ...incoming };
    await json(route, {
      fields: state.profileFields,
      values: state.userProfiles[uid],
    });
    return;
  }
  if (method === "GET" && apiPath === "/profile-fields") {
    await json(route, { fields: state.profileFields, builtInFields: state.profileFields });
    return;
  }
  if (method === "GET" && apiPath === "/vessels/mine") {
    await json(route, [state.vessels[0]]);
    return;
  }
  if (method === "GET" && apiPath === "/charges/mine") {
    await json(route, { charges: [], balanceCents: 0 });
    return;
  }
  if (method === "GET" && apiPath === "/invoices/mine") {
    await json(route, { invoices: [] });
    return;
  }
  if (
    method === "GET" &&
    (apiPath === "/insurance-policies/mine" ||
      apiPath === "/applications/mine" ||
      apiPath === "/permits/mine" ||
      apiPath === "/documents/mine")
  ) {
    await json(route, []);
    return;
  }
  if (method === "GET" && apiPath === "/apply/permit-types") {
    await json(route, state.applyPermitTypes);
    return;
  }
  if (method === "GET" && /^\/apply\/permit-types\/[^/]+\/quote$/.test(apiPath)) {
    await json(route, { feeCents: 25000 });
    return;
  }
  if (method === "GET" && apiPath === "/shop/products") {
    await json(route, []);
    return;
  }
  if (method === "GET" && apiPath === "/inventory/available") {
    await json(route, []);
    return;
  }
  m = /^\/inventory\/by-slug\/([^/]+)$/.exec(apiPath);
  if (method === "GET" && m) {
    if (m[1] !== "kayak-racks") {
      await empty(route, 404);
      return;
    }
    const rawUnit = state.inventoryPlaceDetail[IDS.invUnit].node as Record<string, unknown>;
    const unitNode = { ...rawUnit, holder: null };
    const rootNode = {
      id: IDS.invRoot,
      parentId: null,
      rootId: IDS.invRoot,
      kind: "group",
      name: "Kayak racks",
      slug: "kayak-racks",
      code: "",
      position: 0,
      active: true,
      sharesLocation: false,
      geom: null,
      markerPoint: null,
      traits: {},
      photos: [],
      status: null,
      openCount: 1,
      totalCount: 1,
      capacity: 0,
      unlimited: false,
      heldCount: 0,
      holder: null,
      removedAt: null,
    };
    await json(route, {
      root: { id: IDS.invRoot, name: "Kayak racks", slug: "kayak-racks" },
      traitDefs: [],
      nodes: [rootNode, unitNode],
      permitTypes: [{ id: IDS.permitTypeKayak, name: "Kayak Rack", slug: "kayak-rack", nodeIds: [IDS.invRoot] }],
    });
    return;
  }
  if (method === "GET" && apiPath === "/vessel-types") {
    await json(route, state.vesselTypes);
    return;
  }

  // Admin Chrome Counts & Navigation
  if (method === "GET" && apiPath === "/admin/inventory") {
    await json(route, state.inventoryRoots);
    return;
  }
  if (method === "GET" && apiPath === "/admin/inventory/archived") {
    await json(route, []);
    return;
  }
  if (method === "GET" && apiPath === "/admin/applications/open-count") {
    const count = state.applications.filter((a) =>
      ["submitted", "under_review", "approved", "proposed"].includes(String(a.status)),
    ).length;
    await json(route, { count });
    return;
  }
  if (method === "GET" && apiPath === "/admin/permits/pending-count") {
    await json(route, { count: 0 });
    return;
  }
  if (method === "GET" && apiPath === "/admin/action-items") {
    await json(route, { items: state.actionItems, count: state.actionItems.length });
    return;
  }
  if (method === "GET" && apiPath === "/admin/inbox/count") {
    const unread = state.conversations.filter((c) => Boolean(c.unread)).length;
    await json(route, { unread, capped: false });
    return;
  }
  if (method === "PUT" && apiPath === "/admin/navigation") {
    const body = parseJsonBody(route);
    if (Array.isArray(body.order)) {
      state.adminNavigationOrder = body.order.map(String);
    }
    await json(route, { order: state.adminNavigationOrder });
    return;
  }

  // Search
  if (method === "GET" && apiPath === "/search") {
    const q = (query.get("q") ?? "").trim().toLowerCase();
    const matchStr = (s: unknown) => (q ? String(s ?? "").toLowerCase().includes(q) : true);
    await json(route, {
      people: state.users
        .filter((u) => matchStr(u.displayName) || matchStr(u.email))
        .map((u) => ({
          id: u.id,
          userId: u.id,
          name: u.displayName ?? u.email,
          email: u.email,
          phone: u.phone,
          role: u.role,
          status: u.status,
          authorizedContacts: [],
          tenantSlug: state.tenant.slug,
          tenantName: state.tenant.name,
          to: `/console/users/${u.id}`,
          quickAction: { id: "open", label: "Open", to: `/console/users/${u.id}` },
        })),
      vessels: state.vessels
        .filter((v) => matchStr(v.name))
        .map((v) => ({
          id: v.id,
          name: v.name,
          typeName: v.typeName,
          lengthFt: v.lengthFt,
          ownerName: v.ownerName,
          tenantSlug: state.tenant.slug,
          tenantName: state.tenant.name,
          to: `/console/vessels/${v.id}`,
          quickAction: { id: "open", label: "Open", to: `/console/vessels/${v.id}` },
        })),
      moorings: state.moorings
        .filter((mr) => !mr.removedAt && matchStr(mr.label))
        .map((mr) => ({
          id: mr.id,
          label: mr.label,
          status: mr.status,
          holderName: mr.holderName ?? null,
          vesselName: mr.vesselName ?? null,
          permitNumber: mr.permitNumber ?? null,
          tenantSlug: state.tenant.slug,
          tenantName: state.tenant.name,
          to: `/console/moorings/${mr.id}`,
          quickAction: { id: "open", label: "Open", to: `/console/moorings/${mr.id}` },
        })),
      slips: [],
      permits: state.permits
        .filter((p) => matchStr(p.permitNumber) || matchStr(p.spotLabel))
        .map((p) => ({
          id: p.id,
          permitKey: p.permitNumber ?? p.id,
          permitNumber: p.permitNumber,
          permitTypeName: p.permitTypeName,
          status: p.status,
          holderName: p.holderName,
          locationLabel: p.spotLabel,
          tenantSlug: state.tenant.slug,
          tenantName: state.tenant.name,
          to: `/console/permits/${p.permitNumber ?? p.id}`,
          quickAction: { id: "open", label: "Open", to: `/console/permits/${p.permitNumber ?? p.id}` },
        })),
    });
    return;
  }

  if (method === "GET" && apiPath === "/chart/search") {
    const q = (query.get("q") ?? "").trim().toLowerCase();
    const matchStr = (s: unknown) => (q ? String(s ?? "").toLowerCase().includes(q) : true);
    await json(route, {
      harbors: state.harbors
        .filter((h) => matchStr(h.name))
        .map((h) => ({
          id: h.id,
          name: h.name,
          tenantSlug: state.tenant.slug,
          tenantName: state.tenant.name,
          state: "MA",
          lng: START_VIEW.centerLng,
          lat: START_VIEW.centerLat,
        })),
      moorings: state.moorings
        .filter((mr) => !mr.removedAt && matchStr(mr.label))
        .map((mr) => ({
          id: mr.id,
          label: mr.label,
          status: mr.status,
          tenantSlug: state.tenant.slug,
          tenantName: state.tenant.name,
          state: "MA",
          lng: mr.geom.coordinates[0],
          lat: mr.geom.coordinates[1],
        })),
    });
    return;
  }

  // Harbor Map & Placement Validation
  if (method === "GET" && apiPath === "/map") {
    await json(route, buildMapData(state));
    return;
  }
  if (method === "GET" && apiPath === "/map/depth-at") {
    await json(route, { depthM: 3.4 });
    return;
  }
  if (method === "POST" && apiPath === "/moorings/validate") {
    const body = parseJsonBody(route) as {
      point?: { coordinates?: number[] };
      radiusM?: number | null;
      excludeMooringId?: string | null;
    };
    await json(route, validateMooringPoint(state, body));
    return;
  }

  // Moorings (specific routes BEFORE parameterized /:id)
  if (method === "GET" && apiPath === "/admin/moorings/directory") {
    await json(route, buildMooringsDirectoryPage(state, query));
    return;
  }
  if (method === "GET" && apiPath === "/admin/moorings/directory/map") {
    const mapData = buildMapData(state) as { moorings: { features: unknown[] } };
    await json(route, {
      type: "FeatureCollection",
      features: mapData.moorings.features,
      total: mapData.moorings.features.length,
      cap: 1000,
      truncated: false,
    });
    return;
  }
  if (method === "POST" && apiPath === "/admin/moorings/inspections/bulk") {
    await json(route, { savedCount: 0, errorCount: 0, results: [] });
    return;
  }
  if (method === "GET" && apiPath === "/admin/mooring-field-definitions") {
    await json(route, state.mooringFieldDefinitions);
    return;
  }
  if (method === "GET" && apiPath === "/admin/mooring-fields") {
    await json(route, query.get("archived") === "true" ? [] : state.mooringFields);
    return;
  }
  if (method === "GET" && apiPath === "/admin/restricted-areas") {
    await json(route, query.get("archived") === "true" ? [] : state.restrictedAreas);
    return;
  }
  if (method === "GET" && apiPath === "/admin/table-preferences") {
    await json(route, { items: state.tablePreferences });
    return;
  }
  m = /^\/admin\/table-preferences\/([^/]+)$/.exec(apiPath);
  if (m) {
    if (method === "PUT") {
      const body = parseJsonBody(route);
      const record = {
        listKey: m[1],
        schemaVersion: Number(body.schemaVersion ?? 1),
        columns: body.columns ?? { order: [], hidden: [] },
        density: body.density ?? "comfortable",
        activeView: body.activeView,
        savedViews: body.savedViews,
        updatedAt: new Date().toISOString(),
      };
      state.tablePreferences = [...state.tablePreferences.filter((p) => p.listKey !== m![1]), record];
      await json(route, record);
      return;
    }
    if (method === "DELETE") {
      state.tablePreferences = state.tablePreferences.filter((p) => p.listKey !== m![1]);
      await empty(route, 204);
      return;
    }
  }

  if (method === "GET" && apiPath === "/admin/moorings") {
    const wantArchived = query.get("archived") === "true";
    await json(
      route,
      state.moorings.filter((mr) => (wantArchived ? Boolean(mr.removedAt) : !mr.removedAt)),
    );
    return;
  }
  if (method === "POST" && apiPath === "/admin/moorings") {
    const body = parseJsonBody(route);
    const g = body.geom as { type?: string; coordinates?: [number, number] } | undefined;
    const coords: [number, number] =
      g?.type === "Point" && Array.isArray(g.coordinates) && g.coordinates.length >= 2
        ? [Number(g.coordinates[0]), Number(g.coordinates[1])]
        : [START_VIEW.centerLng, START_VIEW.centerLat];
    const id = `11111111-1111-4111-8111-${String(Date.now()).slice(-12).padStart(12, "0")}`;
    const ownerUserId = typeof body.ownerUserId === "string" && body.ownerUserId ? body.ownerUserId : null;
    const holder = ownerUserId ? state.users.find((u) => u.id === ownerUserId) : null;
    const created: MockState["moorings"][number] = {
      id,
      geom: { type: "Point", coordinates: coords },
      reservedRadiusM: typeof body.reservedRadiusM === "number" ? body.reservedRadiusM : 15,
      status: body.status === "assigned" ? "assigned" : "available",
      tenure: body.status === "assigned" ? "assigned" : "available",
      physicalState:
        typeof body.physicalState === "string"
          ? (body.physicalState as MockState["moorings"][number]["physicalState"])
          : "planned",
      ownerUserId,
      label: typeof body.label === "string" && body.label.trim() ? body.label.trim() : `M-${state.moorings.length + 114}`,
      useClass: typeof body.useClass === "string" ? body.useClass : "Recreational",
      season: typeof body.season === "string" ? body.season : "2026",
      ratedCapacityFt: typeof body.ratedCapacityFt === "number" ? body.ratedCapacityFt : null,
      transientUse: typeof body.transientUse === "boolean" ? body.transientUse : false,
      measuredDepthM: typeof body.measuredDepthM === "number" ? body.measuredDepthM : null,
      shallowestSwingDepthM: typeof body.shallowestSwingDepthM === "number" ? body.shallowestSwingDepthM : null,
      fieldValues: {},
      removedAt: null,
      holderName: holder ? String(holder.displayName ?? "") : null,
      holderEmail: holder ? String(holder.email ?? "") : null,
    };
    state.moorings.push(created);
    await json(route, created);
    return;
  }

  m = /^\/admin\/moorings\/([^/]+)\/tenures$/.exec(apiPath);
  if (method === "GET" && m) {
    const mooring = state.moorings.find((x) => x.id === m![1]);
    const current =
      mooring && mooring.status === "assigned" && mooring.ownerUserId
        ? {
            id: `tenure-${mooring.id}`,
            mooringId: mooring.id,
            active: true,
            holder: {
              userId: mooring.ownerUserId,
              name: mooring.holderName ?? "Holder",
              email: mooring.holderEmail ?? null,
            },
            permit: mooring.permitId
              ? {
                  id: mooring.permitId,
                  permitNumber: mooring.permitNumber ?? "",
                  status: "active",
                  periodStart: "2026-05-01",
                  periodEnd: "2026-10-31",
                }
              : null,
            applicationId: null,
            vessel: mooring.vesselId
              ? {
                  id: mooring.vesselId,
                  name: mooring.vesselName ?? "",
                  vesselTypeName: mooring.vesselType ?? null,
                  lengthFt: mooring.vesselLoaFt ?? null,
                }
              : null,
            startedAt: "2026-05-01T00:00:00Z",
            endedAt: null,
            recordedAt: "2026-05-01T00:00:00Z",
            endedRecordedAt: null,
            sourceKind: "grant",
            sourceRef: mooring.permitNumber ?? null,
            endReason: null,
            notes: "",
          }
        : null;
    await json(route, { mooringId: m[1], current, history: current ? [current] : [] });
    return;
  }

  m = /^\/admin\/moorings\/([^/]+)\/inspections$/.exec(apiPath);
  if (m) {
    const mooringId = m[1];
    if (method === "GET") {
      const list = state.mooringInspections[mooringId] ?? [];
      const latest = list[0] ?? null;
      const latestStatus = String(latest?.result ?? "pass");
      await json(route, {
        summary: {
          mooringId,
          intervalMonths: 12,
          status: latestStatus,
          passed: latestStatus === "pass",
          compliant: latestStatus === "pass",
          overdue: false,
          nextDueAt: "2027-05-10T10:00:00Z",
          latest,
        },
        inspections: list,
      });
      return;
    }
    if (method === "POST") {
      const body = parseJsonBody(route);
      const inspection = {
        id: `insp-${Date.now()}`,
        mooringId,
        inspectedAt: String(body.inspectedAt ?? new Date().toISOString()),
        inspectorName: String(body.inspectorName ?? "Harbormaster"),
        result: String(body.result ?? "pass"),
        notes: String(body.notes ?? ""),
        reportDocumentId: null,
        createdAt: new Date().toISOString(),
        updatedAt: new Date().toISOString(),
      };
      const existing = state.mooringInspections[mooringId] ?? [];
      state.mooringInspections[mooringId] = [inspection, ...existing];
      await json(route, {
        inspection,
        summary: {
          mooringId,
          intervalMonths: 12,
          status: inspection.result,
          passed: inspection.result === "pass",
          compliant: inspection.result === "pass",
          overdue: false,
          nextDueAt: "2027-05-10T10:00:00Z",
          latest: inspection,
        },
      });
      return;
    }
  }

  m = /^\/admin\/moorings\/([^/]+)\/position-checks$/.exec(apiPath);
  if (m) {
    const mooringId = m[1];
    if (method === "GET") {
      await json(route, state.mooringPositionChecks[mooringId] ?? []);
      return;
    }
    if (method === "POST") {
      const body = parseJsonBody(route);
      const createdCheck = {
        id: `pos-${Date.now()}`,
        mooringId,
        observedGeom: body.observedGeom ?? { type: "Point", coordinates: [-70.1841, 42.0475] },
        accuracyM: body.accuracyM ?? 2,
        observedAt: String(body.observedAt ?? new Date().toISOString()),
        source: String(body.source ?? "gps"),
        distanceM: 0.8,
        toleranceM: 5,
        offPosition: false,
        notes: String(body.notes ?? ""),
        createdAt: new Date().toISOString(),
      };
      const existing = state.mooringPositionChecks[mooringId] ?? [];
      state.mooringPositionChecks[mooringId] = [createdCheck, ...existing];
      await json(route, createdCheck);
      return;
    }
  }

  m = /^\/admin\/moorings\/([^/]+)\/photos$/.exec(apiPath);
  if (method === "GET" && m) {
    await json(route, []);
    return;
  }

  m = /^\/admin\/moorings\/([^/]+)$/.exec(apiPath);
  if (m) {
    const mooring = state.moorings.find((x) => x.id === m![1] && !x.removedAt);
    if (!mooring) {
      await empty(route, 404);
      return;
    }
    if (method === "GET") {
      await json(route, mooring);
      return;
    }
    if (method === "PUT") {
      const body = parseJsonBody(route);
      if (body.geom && typeof body.geom === "object") {
        const g = body.geom as { type?: string; coordinates?: [number, number] };
        if (g.type === "Point" && Array.isArray(g.coordinates) && g.coordinates.length >= 2) {
          const val = validateMooringPoint(state, {
            point: { coordinates: g.coordinates },
            excludeMooringId: mooring.id,
          });
          if (!val.valid) {
            await json(route, val, 422);
            return;
          }
          mooring.geom = { type: "Point", coordinates: [Number(g.coordinates[0]), Number(g.coordinates[1])] };
        }
      }
      if (typeof body.physicalState === "string") {
        mooring.physicalState = body.physicalState as MockState["moorings"][number]["physicalState"];
      }
      if (typeof body.label === "string") {
        mooring.label = body.label;
      }
      if (body.ownerUserId === null || body.ownerUserId === "") {
        mooring.ownerUserId = null;
        mooring.holderName = null;
        mooring.holderEmail = null;
      } else if (typeof body.ownerUserId === "string") {
        mooring.ownerUserId = body.ownerUserId;
        const owner = state.users.find((u) => u.id === body.ownerUserId);
        mooring.holderName = owner ? String(owner.displayName ?? "") : null;
        mooring.holderEmail = owner ? String(owner.email ?? "") : null;
      }
      if (body.clearUseClass === true || body.useClass === null) {
        mooring.useClass = null;
      } else if (typeof body.useClass === "string") {
        mooring.useClass = body.useClass;
      }
      if (body.clearSeason === true || body.season === null) {
        mooring.season = null;
      } else if (typeof body.season === "string") {
        mooring.season = body.season;
      }
      if (body.clearTransientUse === true || body.transientUse === null) {
        mooring.transientUse = null;
      } else if (typeof body.transientUse === "boolean") {
        mooring.transientUse = body.transientUse;
      }
      if (body.fieldValues && typeof body.fieldValues === "object") {
        mooring.fieldValues = { ...(body.fieldValues as Record<string, unknown>) };
      }
      if (typeof body.reservedRadiusM === "number") {
        mooring.reservedRadiusM = body.reservedRadiusM;
      } else if (body.clearReservedRadiusM === true) {
        mooring.reservedRadiusM = null;
      }
      if (typeof body.ratedCapacityFt === "number") {
        mooring.ratedCapacityFt = body.ratedCapacityFt;
      } else if (body.clearRatedCapacityFt === true) {
        mooring.ratedCapacityFt = null;
      }
      if (typeof body.measuredDepthM === "number") {
        mooring.measuredDepthM = body.measuredDepthM;
      } else if (body.clearMeasuredDepthM === true) {
        mooring.measuredDepthM = null;
      }
      if (typeof body.shallowestSwingDepthM === "number") {
        mooring.shallowestSwingDepthM = body.shallowestSwingDepthM;
      } else if (body.clearShallowestSwingDepthM === true) {
        mooring.shallowestSwingDepthM = null;
      }
      await empty(route, 204);
      return;
    }
    if (method === "DELETE") {
      mooring.removedAt = new Date().toISOString();
      await empty(route, 204);
      return;
    }
  }

  // Permits, Applications, Waitlists & Invoices
  if (method === "GET" && apiPath === "/admin/permit-types") {
    await json(route, query.get("archived") === "true" ? [] : state.permitTypes);
    return;
  }
  if (method === "GET" && apiPath === "/admin/profile-fields") {
    await json(route, { fields: state.profileFields, builtInFields: state.profileFields });
    return;
  }
  if (method === "GET" && apiPath === "/admin/permits/directory") {
    const view = query.get("view") ?? "needs_action";
    const appItems = state.applications
      .filter((a) => !["granted", "waitlisted", "offered", "rejected"].includes(String(a.status)))
      .map((a) => {
        const vessel = a.vessel as { name?: string; loaFt?: number } | undefined;
        return {
          key: String(a.id),
          href: `/console/applications/${a.id}`,
          applicationId: a.id,
          permitId: null,
          reference: a.reference ?? null,
          permitNumber: a.permitNumber ?? null,
          holderUserId: null,
          holderName: String(a.applicantName ?? ""),
          holderEmail: String(a.applicantEmail ?? ""),
          permitTypeId: IDS.permitTypeMooring,
          permitTypeName: String(a.permitTypeName ?? "Seasonal Mooring"),
          status: String(a.status),
          statusKind: "application" as const,
          applicationStatus: String(a.status),
          conditional: false,
          paymentState: String(a.paymentState ?? "unbilled"),
          balanceCents: Number(a.balanceCents ?? 0),
          feeCents: Number(a.feeCents ?? 25000),
          feeEstimated: Boolean(a.feeEstimated ?? true),
          paidCents: Number(a.paidCents ?? 0),
          paymentFailed: Boolean(a.paymentFailed ?? false),
          year: 2026,
          periodStart: null,
          periodEnd: null,
          spotLabel: null,
          vesselId: null,
          vesselName: vessel?.name ?? null,
          vesselLengthFt: vessel?.loaFt ?? null,
          isMooring: true,
          lane: "action" as "action" | "payment" | "waiting" | "done",
          next: "Review",
          createdAt: "2026-04-01T12:00:00Z",
        };
      });
    const permitItems = state.permits.map((p) => ({
      key: String(p.permitNumber ?? p.id),
      href: `/console/permits/${p.permitNumber ?? p.id}`,
      applicationId: p.applicationId ?? null,
      permitId: p.id,
      reference: null,
      permitNumber: p.permitNumber,
      holderUserId: p.holderUserId,
      holderName: p.holderName ?? "",
      holderEmail: p.holderEmail ?? "",
      permitTypeId: p.permitTypeId,
      permitTypeName: p.permitTypeName,
      status: p.status,
      statusKind: "permit" as const,
      applicationStatus: null,
      conditional: false,
      paymentState: "paid",
      balanceCents: 0,
      feeCents: 25000,
      feeEstimated: false,
      paidCents: 25000,
      paymentFailed: false,
      year: 2026,
      periodStart: p.periodStart,
      periodEnd: p.periodEnd,
      spotLabel: p.spotLabel,
      vesselId: (p.vesselId as string | null | undefined) ?? IDS.vesselSeaBreeze,
      vesselName: (p.vesselName as string | null | undefined) ?? "Sea Breeze",
      vesselLengthFt: (p.vesselLoaFt as number | null | undefined) ?? 28,
      isMooring: true,
      lane: "done" as "action" | "payment" | "waiting" | "done",
      next: "Active",
      createdAt: "2026-05-01T10:00:00Z",
    }));
    const allItems = [...appItems, ...permitItems];
    const items = allItems.filter((item) => {
      if (view === "needs_action") return item.lane === "action";
      if (view === "payment_due") return item.lane === "payment";
      if (view === "active") return item.statusKind === "permit" && item.status === "active";
      if (view === "ending_soon") return false;
      return true;
    });
    await json(route, {
      items,
      meta: {
        page: 1,
        pageSize: 25,
        total: items.length,
        from: items.length > 0 ? 1 : 0,
        to: items.length,
        view,
        sort: "createdAt",
        dir: "desc",
        viewCounts: {
          needs_action: appItems.length,
          payment_due: 0,
          active: permitItems.filter((p) => p.status === "active").length,
          ending_soon: 0,
          all: allItems.length,
        },
      },
      filterOptions: {
        permitTypes: [{ id: IDS.permitTypeMooring, name: "Seasonal Mooring" }],
        years: [2026],
      },
    });
    return;
  }
  if (method === "GET" && apiPath === "/admin/permits/issue/quote") {
    await json(route, { feeCents: 25000, suggestedPermitNumber: "M-2026-099" });
    return;
  }
  if (method === "GET" && apiPath === "/admin/permits") {
    const holderId = query.get("holderUserId");
    const list = holderId ? state.permits.filter((p) => p.holderUserId === holderId) : state.permits;
    await json(route, list);
    return;
  }
  if (method === "GET" && apiPath === "/admin/applications") {
    const userId = query.get("userId");
    const list = userId
      ? state.applications.filter((a) => state.applicationDetails[String(a.id)]?.applicant && (state.applicationDetails[String(a.id)].applicant as { userId?: string }).userId === userId)
      : state.applications;
    await json(route, list);
    return;
  }
  m = /^\/permits\/view\/([^/]+)$/.exec(apiPath);
  if (method === "GET" && m) {
    const view = state.permitViews[decodeURIComponent(m[1])];
    if (!view) {
      await empty(route, 404);
      return;
    }
    await json(route, view);
    return;
  }
  m = /^\/(?:admin\/)?applications\/([^/]+)\/read$/.exec(apiPath);
  if (method === "POST" && m) {
    await empty(route, 204);
    return;
  }
  m = /^\/applications\/([^/]+)\/messages$/.exec(apiPath);
  if (m) {
    const appId = m[1];
    const detail = state.applicationDetails[appId];
    const app = state.applications.find((a) => a.id === appId);
    const view = state.permitViews[appId];
    if (method === "GET") {
      await json(route, Array.isArray(detail?.messages) ? detail.messages : []);
      return;
    }
    if (method === "POST") {
      const body = parseJsonBody(route);
      const authorName = String((detail?.applicant as { displayName?: string } | undefined)?.displayName ?? app?.applicantName ?? "Applicant");
      const msg = {
        id: `msg-${Date.now()}`,
        authorRole: "applicant",
        authorName,
        body: String(body.body ?? ""),
        createdAt: new Date().toISOString(),
      };
      if (detail) {
        if (!Array.isArray(detail.messages)) detail.messages = [];
        (detail.messages as Array<Record<string, unknown>>).push(msg);
        if (detail.status === "awaiting_applicant") detail.status = "under_review";
      }
      if (app && app.status === "awaiting_applicant") app.status = "under_review";
      if (view) {
        if (view.status === "awaiting_applicant") view.status = "under_review";
        if (Array.isArray(view.activity)) {
          (view.activity as Array<Record<string, unknown>>).push({
            kind: "message",
            at: msg.createdAt,
            actorKind: "applicant",
            actorName: msg.authorName,
            summary: "",
            detail: "",
            body: msg.body,
            email: null,
          });
        }
      }
      await json(route, msg);
      return;
    }
  }
  const clearAppActionItem = (appId: string) => {
    state.actionItems = state.actionItems.filter((it) => String(it.href ?? "") !== `/console/applications/${appId}`);
  };
  m = /^\/admin\/applications\/([^/]+)\/propose$/.exec(apiPath);
  if (method === "POST" && m) {
    const appId = m[1];
    const body = parseJsonBody(route);
    if (body.point && typeof body.point === "object") {
      const val = validateMooringPoint(state, { point: body.point as { coordinates?: number[] } });
      if (!val.valid) {
        await json(route, val, 422);
        return;
      }
    }
    const pointStr = body.point ? JSON.stringify(body.point) : "";
    const detail = state.applicationDetails[appId];
    const app = state.applications.find((a) => a.id === appId);
    const view = state.permitViews[appId];
    const at = new Date().toISOString();
    if (detail) {
      detail.status = "proposed";
      if (pointStr) detail.proposedPoint = pointStr;
      if (typeof body.permitNumber === "string") detail.permitNumber = body.permitNumber;
    }
    if (app) app.status = "proposed";
    if (view) {
      view.status = "proposed";
      if (pointStr) {
        view.location = { kind: "mooring", label: typeof body.permitNumber === "string" ? body.permitNumber : "", point: pointStr };
      }
      if (Array.isArray(view.activity)) {
        (view.activity as Array<Record<string, unknown>>).push({
          kind: "status",
          at,
          actorKind: "harbormaster",
          actorName: "Harbormaster Alex",
          summary: "Proposed location",
          detail: typeof body.note === "string" ? body.note : "",
          email: null,
        });
      }
    }
    clearAppActionItem(appId);
    await empty(route, 204);
    return;
  }
  m = /^\/admin\/applications\/([^/]+)\/grant$/.exec(apiPath);
  if (method === "POST" && m) {
    const appId = m[1];
    const body = parseJsonBody(route);
    const detail = state.applicationDetails[appId];
    const app = state.applications.find((a) => a.id === appId);
    const view = state.permitViews[appId];
    const permitNumber = String(body.permitNumber ?? detail?.permitNumber ?? "M-2026-099");

    let effectivePoint: { type?: string; coordinates?: [number, number] } | undefined;
    if (body.point && typeof body.point === "object") {
      const pt = body.point as { type?: string; coordinates?: [number, number] };
      if (pt.type === "Point" && Array.isArray(pt.coordinates)) {
        effectivePoint = pt;
      }
    } else if (body.point === undefined) {
      const rawPoint = String(detail?.proposedPoint || detail?.point || app?.point || "");
      if (rawPoint) {
        try {
          const parsed = JSON.parse(rawPoint) as { type?: string; coordinates?: [number, number] };
          if (parsed?.type === "Point" && Array.isArray(parsed.coordinates)) {
            effectivePoint = parsed;
          }
        } catch {
          // Ignore invalid JSON string on stored point
        }
      }
    }

    if (effectivePoint?.type === "Point" && Array.isArray(effectivePoint.coordinates)) {
      const val = validateMooringPoint(state, { point: effectivePoint });
      if (!val.valid) {
        await json(route, val, 422);
        return;
      }
    }

    const suffix = appId.replace(/[^a-f0-9]/gi, "").slice(-4).padStart(4, "0");
    const permitId = `44444444-4444-4444-8444-00000000${suffix}`;
    const mooringId =
      effectivePoint?.type === "Point" && Array.isArray(effectivePoint.coordinates)
        ? `11111111-1111-4111-8111-00000000${suffix}`
        : typeof detail?.mooringId === "string" && detail.mooringId
          ? detail.mooringId
          : null;

    const applicant = detail?.applicant as { userId?: string; displayName?: string; email?: string } | undefined;
    const vessel = detail?.vessel as { id?: string; name?: string; typeName?: string; lengthFt?: number } | undefined;
    const holderUserId = String(applicant?.userId ?? IDS.userSam);
    const holderName = String(applicant?.displayName ?? app?.applicantName ?? "Sam Skipper");
    const holderEmail = String(applicant?.email ?? app?.applicantEmail ?? "sam@example.com");
    const vesselId = String(vessel?.id ?? IDS.vesselSaltSpray);
    const vesselName = String(vessel?.name ?? (app?.vessel as { name?: string } | undefined)?.name ?? "Salt Spray");
    const vesselType = String(vessel?.typeName ?? (app?.vessel as { type?: string } | undefined)?.type ?? "Sailboat");
    const vesselLoaFt = Number(vessel?.lengthFt ?? (app?.vessel as { loaFt?: number } | undefined)?.loaFt ?? 24);

    if (mooringId && effectivePoint?.coordinates) {
      state.moorings.push({
        id: mooringId,
        geom: { type: "Point", coordinates: [effectivePoint.coordinates[0], effectivePoint.coordinates[1]] },
        reservedRadiusM: 15,
        status: "assigned",
        tenure: "assigned",
        physicalState: "planned",
        ownerUserId: holderUserId,
        label: permitNumber,
        useClass: "Recreational",
        season: "2026",
        ratedCapacityFt: vesselLoaFt,
        transientUse: false,
        measuredDepthM: 3.5,
        shallowestSwingDepthM: 3.5,
        fieldValues: {},
        removedAt: null,
        holderName,
        holderEmail,
        vesselId,
        vesselName,
        vesselType,
        vesselLoaFt,
        permitId,
        permitNumber,
      });
    }
    const grantedPermit = {
      id: permitId,
      permitTypeId: IDS.permitTypeMooring,
      permitTypeName: String(app?.permitTypeName ?? "Seasonal Mooring"),
      permitNumber,
      status: "active",
      periodStart: "2026-05-01",
      periodEnd: "2026-10-31",
      fieldValues: (body.fieldValues as Record<string, unknown>) ?? {},
      spotLabel: permitNumber,
      mooringId,
      conditional: Boolean(body.conditional),
      standardConditions: "Inspect tackle annually by June 1.",
      specialConditions: String(body.specialConditions ?? ""),
      holderUserId,
      holderEmail,
      holderName,
      vesselId,
      vesselName,
      vesselLoaFt,
      applicationId: appId,
    };
    state.permits.push(grantedPermit);
    if (detail) {
      detail.status = "granted";
      detail.permitNumber = permitNumber;
      if (mooringId) detail.mooringId = mooringId;
    }
    if (app) {
      app.status = "granted";
      app.permitNumber = permitNumber;
      app.permitStatus = "active";
      if (mooringId) app.mooringId = mooringId;
    }
    if (view) {
      view.phase = "granted";
      view.status = "active";
      view.permitNumber = permitNumber;
      view.permitId = permitId;
      view.periodStart = "2026-05-01";
      view.periodEnd = "2026-10-31";
      view.conditional = Boolean(body.conditional);
      view.specialConditions = String(body.specialConditions ?? "");
      view.location = effectivePoint
        ? {
            kind: "mooring",
            label: permitNumber,
            point: JSON.stringify(effectivePoint),
          }
        : {
            kind: detail?.mooringId ? "mooring" : "none",
            label: permitNumber,
            point: "",
          };
      if (Array.isArray(view.activity)) {
        (view.activity as Array<Record<string, unknown>>).push({
          kind: "status",
          at: new Date().toISOString(),
          actorKind: "harbormaster",
          actorName: "Harbormaster Alex",
          summary: "Permit granted",
          detail: typeof body.note === "string" ? body.note : "",
          email: null,
        });
      }
      state.permitViews[permitNumber] = view;
      state.permitViews[permitId] = view;
    }
    clearAppActionItem(appId);
    await empty(route, 204);
    return;
  }
  m = /^\/admin\/applications\/([^/]+)\/request-info$/.exec(apiPath);
  if (method === "POST" && m) {
    const appId = m[1];
    const body = parseJsonBody(route);
    const detail = state.applicationDetails[appId];
    const app = state.applications.find((a) => a.id === appId);
    const view = state.permitViews[appId];
    const msg = {
      id: `msg-${Date.now()}`,
      authorRole: "hm",
      authorName: "Harbormaster Alex",
      body: String(body.body ?? ""),
      createdAt: new Date().toISOString(),
    };
    if (detail) {
      detail.status = "awaiting_applicant";
      if (!Array.isArray(detail.messages)) detail.messages = [];
      (detail.messages as Array<Record<string, unknown>>).push(msg);
    }
    if (app) app.status = "awaiting_applicant";
    if (view) {
      view.status = "awaiting_applicant";
      if (Array.isArray(view.activity)) {
        (view.activity as Array<Record<string, unknown>>).push(
          {
            kind: "status",
            at: msg.createdAt,
            actorKind: "harbormaster",
            actorName: msg.authorName,
            summary: "Requested more information",
            detail: "",
            email: null,
          },
          {
            kind: "message",
            at: msg.createdAt,
            actorKind: "harbormaster",
            actorName: msg.authorName,
            summary: "",
            detail: "",
            body: msg.body,
            email: null,
          },
        );
      }
    }
    clearAppActionItem(appId);
    await empty(route, 204);
    return;
  }
  m = /^\/admin\/applications\/([^/]+)\/(waitlist|reject|offer)$/.exec(apiPath);
  if (method === "POST" && m) {
    const appId = m[1];
    const action = m[2];
    const nextStatus = action === "waitlist" ? "waitlisted" : action === "reject" ? "rejected" : "offered";
    const detail = state.applicationDetails[appId];
    const app = state.applications.find((a) => a.id === appId);
    const view = state.permitViews[appId];
    if (detail) detail.status = nextStatus;
    if (app) app.status = nextStatus;
    if (view) {
      view.status = nextStatus;
      if (Array.isArray(view.activity)) {
        (view.activity as Array<Record<string, unknown>>).push({
          kind: "status",
          at: new Date().toISOString(),
          actorKind: "harbormaster",
          actorName: "Harbormaster Alex",
          summary: `Application ${nextStatus}`,
          detail: "",
          email: null,
        });
      }
    }
    clearAppActionItem(appId);
    await empty(route, 204);
    return;
  }
  m = /^\/admin\/applications\/([^/]+)\/messages$/.exec(apiPath);
  if (method === "POST" && m) {
    const appId = m[1];
    const detail = state.applicationDetails[appId];
    const view = state.permitViews[appId];
    const body = parseJsonBody(route);
    const msg = {
      id: `msg-${Date.now()}`,
      authorRole: "hm",
      authorName: "Harbormaster Alex",
      body: String(body.body ?? ""),
      createdAt: new Date().toISOString(),
    };
    if (detail) {
      if (!Array.isArray(detail.messages)) detail.messages = [];
      (detail.messages as Array<Record<string, unknown>>).push(msg);
    }
    if (view && Array.isArray(view.activity)) {
      (view.activity as Array<Record<string, unknown>>).push({
        kind: "message",
        at: msg.createdAt,
        actorKind: "harbormaster",
        actorName: msg.authorName,
        summary: "",
        detail: "",
        body: msg.body,
        email: null,
      });
    }
    await json(route, msg);
    return;
  }
  m = /^\/admin\/applications\/([^/]+)$/.exec(apiPath);
  if (method === "GET" && m) {
    const detail = state.applicationDetails[m[1]];
    if (!detail) {
      await empty(route, 404);
      return;
    }
    await json(route, detail);
    return;
  }
  if (method === "GET" && apiPath === "/admin/waitlist/directory") {
    const view = query.get("view") ?? "all";
    const waiting = state.applications.filter((a) => a.status === "waitlisted" || a.status === "offered");
    const items = waiting.map((a, i) => ({
      id: a.id,
      reference: a.reference,
      applicationNumber: 42 + i,
      status: a.status,
      permitTypeId: IDS.permitTypeMooring,
      permitTypeName: "Seasonal Mooring",
      position: i + 1,
      queueSize: waiting.length,
      waitlistedAt: a.waitlistedAt ?? "2026-03-10T14:00:00Z",
      createdAt: "2026-03-10T14:00:00Z",
      rejectedOffers: 0,
      applicantUserId: IDS.userJane,
      applicantName: a.applicantName ?? "Jane Doe",
      applicantEmail: a.applicantEmail,
      vesselId: IDS.vesselSeaBreeze,
      vesselName: "Sea Breeze",
      vesselTypeName: "Sailboat",
      vesselLengthFt: 28,
      location: { id: IDS.mooringField1, kind: "mooring_field", label: "MacMillan Inner Field", isOffered: false },
      suppressed: false,
      redactedFields: [],
    }));
    await json(route, {
      queues: [
        {
          id: IDS.permitTypeMooring,
          name: "Seasonal Mooring",
          slug: "seasonal-mooring",
          waitlistMode: "when_full",
          active: true,
          totalCount: items.length,
          waitlistedCount: items.length,
          offeredCount: 0,
        },
      ],
      publicEnabled: true,
      items,
      meta: {
        page: 1,
        pageSize: 25,
        total: items.length,
        from: items.length > 0 ? 1 : 0,
        to: items.length,
        view,
        sort: "rank",
        dir: "asc",
        viewCounts: { all: items.length, waitlisted: items.length, offered: 0 },
      },
    });
    return;
  }
  if (method === "GET" && apiPath === "/admin/invoices") {
    const holderId = query.get("holderUserId");
    const list = holderId ? state.invoices.filter((inv) => inv.holderUserId === holderId) : state.invoices;
    await json(route, list);
    return;
  }
  if (method === "GET" && apiPath === "/admin/charges") {
    await json(route, state.charges);
    return;
  }
  m = /^\/invoices\/([^/]+)$/.exec(apiPath);
  if (method === "GET" && m) {
    const inv = state.invoices.find((x) => x.id === m![1] || x.reference === m![1]);
    if (!inv) {
      await empty(route, 404);
      return;
    }
    await json(route, inv);
    return;
  }

  // People & Users
  if (method === "GET" && apiPath === "/admin/harbor/users") {
    await json(
      route,
      state.users.map((u) => ({ id: u.id, email: u.email, displayName: u.displayName })),
    );
    return;
  }
  if (method === "GET" && apiPath === "/admin/roles") {
    await json(route, [
      { key: "user", label: "Customer", description: "A resident or visitor." },
      { key: "admin", label: "Admin", description: "Works for the municipality." },
    ]);
    return;
  }
  if (method === "GET" && apiPath === "/admin/people/directory") {
    const view = query.get("view") ?? "all";
    const items = state.users.map((u) => ({
      id: u.id,
      identityId: u.id,
      kind: "individual",
      displayName: u.displayName,
      email: u.email,
      emailVerified: true,
      phone: u.phone,
      role: u.role,
      status: u.status,
      hasAccount: false,
      vesselCount: u.vesselCount,
      balanceCents: 0,
      hasBillingHistory: false,
      holds: [],
      customerSince: "2025-05-01T10:00:00Z",
      mailingAddress: "Provincetown, MA",
      residency: null,
      preferredContact: null,
      photoUpdatedAt: null,
      twoFactorKinds: [],
    }));
    await json(route, {
      items,
      meta: {
        page: 1,
        pageSize: 25,
        total: items.length,
        from: 1,
        to: items.length,
        view,
        sort: "name",
        dir: "asc",
        viewCounts: { all: items.length, holders: 1, waitlist: 1, owes: 0, admin: 0, blocked: 0 },
      },
    });
    return;
  }
  if (method === "GET" && apiPath === "/admin/users") {
    await json(route, state.users);
    return;
  }
  m = /^\/admin\/users\/([^/]+)\/profile$/.exec(apiPath);
  if (m) {
    const uid = m[1];
    if (method === "GET") {
      await json(route, { fields: state.profileFields, values: state.userProfiles[uid] ?? { full_address: "" } });
      return;
    }
    if (method === "PUT") {
      const body = parseJsonBody(route);
      const incoming = (body.values && typeof body.values === "object" ? body.values : body) as Record<string, unknown>;
      state.userProfiles[uid] = { ...(state.userProfiles[uid] ?? {}), ...incoming };
      for (const detail of Object.values(state.applicationDetails)) {
        const applicant = detail.applicant as { userId?: string; profileValues?: Record<string, unknown> } | undefined;
        if (applicant?.userId === uid) {
          applicant.profileValues = { ...(applicant.profileValues ?? {}), ...incoming };
        }
      }
      await empty(route, 204);
      return;
    }
  }
  m = /^\/admin\/users\/([^/]+)\/vessels$/.exec(apiPath);
  if (method === "GET" && m) {
    await json(route, state.vessels.filter((v) => v.userId === m![1]));
    return;
  }
  m = /^\/admin\/users\/([^/]+)\/(insurance|documents)$/.exec(apiPath);
  if (method === "GET" && m) {
    await json(route, []);
    return;
  }
  m = /^\/admin\/users\/([^/]+)\/permissions$/.exec(apiPath);
  if (method === "GET" && m) {
    await json(route, { role: "user", permissions: [] });
    return;
  }
  m = /^\/admin\/users\/([^/]+)\/account$/.exec(apiPath);
  if (method === "GET" && m) {
    await json(route, { allowed: false, limitCents: null, unbilledCents: 0, unbilledCount: 0, unpaidCents: 0, lines: [] });
    return;
  }
  m = /^\/admin\/users\/([^/]+)\/thread$/.exec(apiPath);
  if (method === "GET" && m) {
    const user = state.users.find((u) => u.id === m![1]);
    await json(route, {
      id: null,
      userId: m[1],
      personName: String(user?.displayName ?? "Resident"),
      personEmail: String(user?.email ?? ""),
      awaitingPerson: false,
      readAt: null,
      canSend: true,
      cannotSendReason: null,
      messages: [],
    });
    return;
  }
  m = /^\/admin\/users\/([^/]+)\/thread\/read$/.exec(apiPath);
  if (method === "POST" && m) {
    await empty(route, 204);
    return;
  }
  m = /^\/admin\/users\/([^/]+)$/.exec(apiPath);
  if (method === "GET" && m) {
    const user = state.users.find((u) => u.id === m![1]);
    if (!user) {
      await empty(route, 404);
      return;
    }
    await json(route, user);
    return;
  }

  // Vessels
  if (method === "GET" && apiPath === "/admin/vessels/directory") {
    const view = query.get("view") ?? "all";
    const items = state.vessels.map((v) => ({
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
      registrationNumber: "MS-1234",
      townPermitNumber: v.id === IDS.vesselSeaBreeze ? "M-2026-015" : null,
      hullId: null,
      draftFt: 4.5,
      makeModel: "Catalina",
      insuranceStatus: "not_needed",
      insuranceExpiryDate: null,
      insurancePolicyId: null,
      locations: [],
      heroPhotoId: null,
      removedAt: null,
      fieldValues: {},
    }));
    await json(route, {
      items,
      meta: {
        page: 1,
        pageSize: 25,
        total: items.length,
        from: 1,
        to: items.length,
        view,
        sort: "name",
        dir: "asc",
        viewCounts: { all: items.length, on_location: 1, insurance_needed: 0, removed: 0 },
      },
    });
    return;
  }
  if (method === "GET" && apiPath === "/admin/vessels") {
    await json(route, state.vessels);
    return;
  }
  m = /^\/(?:admin\/)?vessels\/([^/]+)\/(photos|documents|records|timeline)$/.exec(apiPath);
  if (method === "GET" && m) {
    await json(route, []);
    return;
  }
  m = /^\/admin\/vessels\/([^/]+)\/tender-links$/.exec(apiPath);
  if (method === "GET" && m) {
    await json(route, { vesselId: m[1], tenders: [], parentVessels: [] });
    return;
  }
  m = /^\/(?:admin\/)?vessels\/([^/]+)\/messages$/.exec(apiPath);
  if (method === "GET" && m) {
    const v = state.vessels.find((x) => x.id === m![1]);
    await json(route, {
      id: null,
      vesselId: m[1],
      vesselName: String(v?.name ?? "Vessel"),
      ownerMemberId: v?.ownerMemberId ?? null,
      ownerName: String(v?.ownerName ?? ""),
      removedAt: null,
      awaitingOwner: false,
      readAt: null,
      canSend: true,
      cannotSendReason: null,
      messages: [],
    });
    return;
  }
  m = /^\/(?:admin\/)?vessels\/([^/]+)\/messages\/read$/.exec(apiPath);
  if (method === "POST" && m) {
    await empty(route, 204);
    return;
  }
  m = /^\/(?:admin\/)?vessels\/([^/]+)$/.exec(apiPath);
  if (method === "GET" && m) {
    const v = state.vessels.find((x) => x.id === m![1]);
    if (!v) {
      await empty(route, 404);
      return;
    }
    await json(route, v);
    return;
  }

  // Areas
  if (method === "GET" && apiPath === "/admin/areas/directory") {
    const view = query.get("view") ?? "all";
    const activeMoorings = state.moorings.filter((mr) => !mr.removedAt);
    const items = [
      {
        id: IDS.mooringField1,
        kind: "mooring_field",
        name: "MacMillan Inner Field",
        harborName: "Provincetown Harbor",
        hasGeometry: true,
        areaSqM: 120_000,
        centroidLng: START_VIEW.centerLng,
        centroidLat: START_VIEW.centerLat,
        archived: false,
        removedAt: null,
        createdAt: "2026-01-01T00:00:00Z",
        mooringCount: activeMoorings.length,
        assignedMooringCount: activeMoorings.filter((mr) => mr.status === "assigned").length,
        availableMooringCount: activeMoorings.filter((mr) => mr.status === "available").length,
        waitlistOpen: true,
        waitingCount: 1,
        minDepthM: 2.5,
        maxDepthM: 5.5,
      },
      {
        id: IDS.restrictedArea1,
        kind: "restricted_area",
        name: "Ferry Approach Channel",
        harborName: "Provincetown Harbor",
        hasGeometry: true,
        areaSqM: 25_000,
        centroidLng: -70.18732,
        centroidLat: 42.0477,
        archived: false,
        removedAt: null,
        createdAt: "2026-01-01T00:00:00Z",
      },
    ];
    await json(route, {
      items,
      meta: {
        page: 1,
        pageSize: 25,
        total: items.length,
        from: 1,
        to: items.length,
        view,
        sort: "name",
        dir: "asc",
        viewCounts: { all: 2, mooring_fields: 1, restricted: 1, archived: 0 },
      },
    });
    return;
  }
  if (method === "GET" && apiPath === "/admin/areas/directory/map") {
    await json(route, {
      type: "FeatureCollection",
      features: [],
      total: 2,
      mappedTotal: 2,
      missingGeometryCount: 0,
      cap: 1000,
      truncated: false,
    });
    return;
  }
  m = /^\/admin\/areas\/([^/]+)\/([^/]+)\/detail$/.exec(apiPath);
  if (method === "GET" && m) {
    const kind = m[1];
    const id = m[2];
    const area =
      kind === "mooring_field"
        ? state.mooringFields.find((f) => f.id === id)
        : state.restrictedAreas.find((r) => r.id === id);
    if (!area) {
      await empty(route, 404);
      return;
    }
    await json(route, {
      area: {
        id: area.id,
        kind,
        name: area.name,
        harborName: "Provincetown Harbor",
        archived: false,
        removedAt: null,
        createdAt: "2026-01-01T00:00:00Z",
        hasGeometry: true,
        geometry: area.geom,
        bbox: [-70.204, 42.0466, -70.168, 42.06],
        centroidLng: START_VIEW.centerLng,
        centroidLat: START_VIEW.centerLat,
        areaSqM: 120_000,
        waitlistOpen: kind === "mooring_field",
        waitingCount: kind === "mooring_field" ? 1 : 0,
      },
      moorings: [],
      waitlist: [],
      activity: [],
    });
    return;
  }

  // Inventory Records & Places
  m = /^\/admin\/inventory\/nodes\/([^/]+)\/photos$/.exec(apiPath);
  if (method === "GET" && m) {
    await json(route, []);
    return;
  }
  m = /^\/admin\/inventory\/nodes\/([^/]+)\/detail$/.exec(apiPath);
  if (method === "GET" && m) {
    const detail = state.inventoryPlaceDetail[m[1]];
    if (!detail) {
      await empty(route, 404);
      return;
    }
    await json(route, detail);
    return;
  }
  m = /^\/admin\/inventory\/nodes\/([^/]+)$/.exec(apiPath);
  if (method === "PATCH" && m) {
    const detail = state.inventoryPlaceDetail[m[1]];
    if (!detail) {
      await empty(route, 404);
      return;
    }
    await json(route, detail.node);
    return;
  }
  m = /^\/admin\/inventory\/([^/]+)\/records$/.exec(apiPath);
  if (method === "GET" && m) {
    await json(route, {
      root: state.inventoryRoots[0],
      traitDefs: [],
      sites: [],
      permitTypes: [{ id: IDS.permitTypeKayak, name: "Kayak Rack", slug: "kayak-rack" }],
      items: state.inventoryRecords,
      meta: {
        page: 1,
        pageSize: 25,
        total: state.inventoryRecords.length,
        from: 1,
        to: state.inventoryRecords.length,
        view: query.get("view") ?? "all",
        sort: "place",
        dir: "asc",
        viewCounts: { all: 1, open: 1, shared: 0, retired: 0 },
      },
    });
    return;
  }
  m = /^\/admin\/inventory\/by-slug\/([^/]+)$/.exec(apiPath);
  if (method === "GET" && m) {
    if (m[1] !== "kayak-racks") {
      await empty(route, 404);
      return;
    }
    const unitNode = state.inventoryPlaceDetail[IDS.invUnit].node;
    const rootNode = {
      id: IDS.invRoot,
      parentId: null,
      rootId: IDS.invRoot,
      kind: "group",
      name: "Kayak racks",
      slug: "kayak-racks",
      code: "",
      position: 0,
      active: true,
      sharesLocation: false,
      geom: null,
      markerPoint: null,
      traits: {},
      photos: [],
      status: null,
      openCount: 1,
      totalCount: 1,
      capacity: 0,
      unlimited: false,
      heldCount: 0,
      holder: null,
      removedAt: null,
    };
    await json(route, {
      root: rootNode,
      traitDefs: [],
      nodes: [rootNode, unitNode],
      linkedTypes: [
        {
          nodeId: IDS.invRoot,
          permitTypeId: IDS.permitTypeKayak,
          permitTypeName: "Kayak Rack",
        },
      ],
    });
    return;
  }
  m = /^\/admin\/inventory\/([^/]+)$/.exec(apiPath);
  if (method === "GET" && m) {
    if (m[1] !== IDS.invRoot) {
      await empty(route, 404);
      return;
    }
    const unitNode = state.inventoryPlaceDetail[IDS.invUnit].node;
    const rootNode = {
      id: IDS.invRoot,
      parentId: null,
      rootId: IDS.invRoot,
      kind: "group",
      name: "Kayak racks",
      slug: "kayak-racks",
      code: "",
      position: 0,
      active: true,
      sharesLocation: false,
      geom: null,
      markerPoint: null,
      traits: {},
      photos: [],
      status: null,
      openCount: 1,
      totalCount: 1,
      capacity: 0,
      unlimited: false,
      heldCount: 0,
      holder: null,
      removedAt: null,
    };
    await json(route, {
      root: rootNode,
      traitDefs: [],
      nodes: [rootNode, unitNode],
      linkedTypes: [
        {
          nodeId: IDS.invRoot,
          permitTypeId: IDS.permitTypeKayak,
          permitTypeName: "Kayak Rack",
        },
      ],
    });
    return;
  }

  // PATONs
  m = /^\/admin\/patons\/([^/]+)\/photos$/.exec(apiPath);
  if (method === "GET" && m) {
    await json(route, []);
    return;
  }
  m = /^\/admin\/patons\/([^/]+)\/cg-2554$/.exec(apiPath);
  if (method === "GET" && m) {
    const paton = state.patons.find((p) => p.id === m![1]);
    if (!paton) {
      await empty(route, 404);
      return;
    }
    await json(route, {
      municipalityName: state.tenant.name,
      paton,
      permittedDms: "42°02'56.4\"N 70°11'06.0\"W",
      latestCheck: null,
      generatedAt: "2026-12-16T00:00:00Z",
    });
    return;
  }
  m = /^\/admin\/patons\/([^/]+)$/.exec(apiPath);
  if (method === "GET" && m) {
    const paton = state.patons.find((p) => p.id === m![1]);
    if (!paton) {
      await empty(route, 404);
      return;
    }
    await json(route, { paton, checks: [] });
    return;
  }

  // Logbook & Incidents
  if (method === "GET" && apiPath === "/admin/activity") {
    await json(route, { items: [], latestRecordedAt: "2026-12-16T00:00:00Z" });
    return;
  }
  if (method === "GET" && apiPath === "/admin/activity/counts") {
    await json(route, { counts: {} });
    return;
  }
  if (method === "GET" && apiPath === "/admin/activity/vessels") {
    await json(route, []);
    return;
  }
  if (method === "GET" && apiPath === "/admin/log-entries") {
    await json(route, []);
    return;
  }
  if (method === "GET" && apiPath === "/admin/incidents/shared") {
    await json(route, []);
    return;
  }
  if (method === "GET" && apiPath === "/admin/incidents/share-targets") {
    await json(route, []);
    return;
  }
  if (method === "GET" && apiPath === "/admin/incidents") {
    await json(route, state.incidents);
    return;
  }
  m = /^\/admin\/incidents\/([^/]+)$/.exec(apiPath);
  if (method === "GET" && m) {
    const inc = state.incidentDetails[m[1]];
    if (!inc) {
      await empty(route, 404);
      return;
    }
    await json(route, inc);
    return;
  }

  // Messages
  if (method === "GET" && apiPath === "/admin/inbox") {
    await json(route, { items: state.conversations });
    return;
  }
  if (method === "GET" && apiPath === "/admin/messages/channels") {
    await json(route, [
      { key: "email", label: "Email", available: true, description: "Sent to the person's email address." },
      { key: "in_app", label: "In the app", available: true, description: "Shown in Messages." },
      { key: "sms", label: "Text message", available: false, description: "SMS not configured." },
    ]);
    return;
  }
  if (method === "GET" && apiPath === "/admin/messages") {
    await json(route, state.broadcasts);
    return;
  }
  m = /^\/admin\/messages\/([^/]+)$/.exec(apiPath);
  if (method === "GET" && m) {
    const b = state.broadcasts.find((x) => x.id === m![1]);
    if (!b) {
      await empty(route, 404);
      return;
    }
    await json(route, { ...b, audience: { everyone: true }, recipients: [] });
    return;
  }

  // Harbor Setup, Security, Vessel Types, Finance & Accounting
  if (method === "GET" && apiPath === "/admin/harbors") {
    await json(route, query.get("archived") === "true" ? [] : state.harbors);
    return;
  }
  if (method === "GET" && apiPath === "/admin/patons") {
    await json(route, query.get("archived") === "true" ? [] : state.patons);
    return;
  }
  if (
    method === "GET" &&
    (apiPath === "/admin/structures" ||
      apiPath === "/admin/depth-survey/archived" ||
      apiPath === "/admin/sonar-survey/archived" ||
      apiPath === "/admin/survey-layers/archived" ||
      apiPath === "/admin/products")
  ) {
    await json(route, []);
    return;
  }
  if (
    method === "GET" &&
    (apiPath === "/admin/depth-survey" ||
      apiPath === "/admin/sonar-survey" ||
      apiPath === "/admin/sonar-survey/job" ||
      /^\/admin\/survey-layer\/(eelgrass|mooring_block)$/.test(apiPath))
  ) {
    await fulfillExpected4xx(route, tracker, 404);
    return;
  }
  if (method === "PUT" && apiPath === "/admin/harbor/settings") {
    const body = parseJsonBody(route);
    Object.assign(state.mapSettings, body);
    await empty(route, 204);
    return;
  }
  if (method === "GET" && apiPath === "/admin/two-factor/policy") {
    await json(route, state.twoFactorPolicy);
    return;
  }
  if (method === "PUT" && apiPath === "/admin/two-factor/policy") {
    const body = parseJsonBody(route);
    state.twoFactorPolicy = {
      employees: Boolean(body.employees),
      customers: Boolean(body.customers),
    };
    await json(route, state.twoFactorPolicy);
    return;
  }
  if (method === "GET" && apiPath === "/admin/finance/status") {
    await json(route, {
      configured: true,
      connected: false,
      readiness: "not_connected",
      canAcceptPayments: false,
      cardPaymentsStatus: "unknown",
      payoutsStatus: "unknown",
      bankPaymentsStatus: "unknown",
      bankMethodEnabled: false,
      canAcceptBankPayments: false,
      requirementsDue: 0,
      futureRequirementsDue: 0,
      closed: false,
    });
    return;
  }
  if (method === "GET" && apiPath === "/admin/gl-codes") {
    await json(route, query.get("archived") === "true" ? [] : state.glCodes);
    return;
  }
  if (method === "GET" && apiPath === "/admin/finance-settings") {
    await json(route, state.financeSettings);
    return;
  }
  if (method === "PUT" && apiPath === "/admin/finance-settings") {
    const body = parseJsonBody(route);
    Object.assign(state.financeSettings, body);
    await json(route, state.financeSettings);
    return;
  }
  if (method === "GET" && apiPath === "/admin/vessel-types") {
    if (query.get("archived") === "true") {
      await json(route, { types: [], builtInFields: [] });
    } else {
      await json(route, {
        types: [
          {
            id: IDS.vesselTypeSail,
            name: "Sailboat",
            slug: "sailboat",
            position: 1,
            builtIn: true,
            active: true,
            insuranceShow: "always",
            insuranceRequired: "optional",
            vesselCount: state.vessels.length,
            fields: [],
            removedAt: null,
          },
        ],
        builtInFields: [],
      });
    }
    return;
  }
  if (method === "GET" && apiPath === "/admin/accounting/earned") {
    await json(route, {
      from: "2026-01-01",
      to: "2026-12-31",
      timeZone: "America/New_York",
      collectedCents: 0,
      refundedCents: 0,
      netCents: 0,
      clearingCents: 0,
      byGlCode: [],
      byMethod: [],
      collected: [],
      refunded: [],
    });
    return;
  }
  if (method === "GET" && apiPath === "/admin/accounting/owed") {
    await json(route, {
      asOf: "2026-12-16T00:00:00Z",
      totalCents: 25000,
      aging: { currentCents: 25000, days31To60Cents: 0, days61To90Cents: 0, over90Cents: 0 },
      byGlCode: [],
      byHolder: [],
      lines: [],
    });
    return;
  }

  // Platform Console (Apex)
  if (method === "GET" && apiPath === "/admin/authorities/compare") {
    await json(route, {
      fields: [],
      lengthFt: 25,
      taxpayer: true,
      use: "recreational",
      includeHidden: false,
      rows: [],
    });
    return;
  }
  if (method === "GET" && apiPath === "/admin/authorities") {
    await json(route, state.authorities);
    return;
  }
  if (method === "GET" && apiPath === "/admin/tenants") {
    await json(route, state.municipalities);
    return;
  }
  m = /^\/admin\/tenants\/by-slug\/([^/]+)$/.exec(apiPath);
  if (method === "GET" && m) {
    if (m[1] !== "provincetown") {
      await empty(route, 404);
      return;
    }
    await json(route, {
      ...state.municipalities[0],
      admins: [
        {
          id: IDS.adminUser,
          email: "harbormaster@provincetown-ma.gov",
          phone: "+15085550100",
          role: "admin",
          status: "active",
          displayName: "Harbormaster Alex",
          emailVerified: true,
          vesselCount: 0,
          photoUpdatedAt: null,
          twoFactorKinds: [],
        },
      ],
      location: {
        centerLat: START_VIEW.centerLat,
        centerLng: START_VIEW.centerLng,
        zoom: START_VIEW.defaultZoom,
      },
      town: {
        geoid: "2500155500",
        name: "Provincetown",
        state: "MA",
        suggestedSlug: "provincetown",
        website: state.townWebsite["2500155500"] ?? "https://www.provincetown-ma.gov",
      },
    });
    return;
  }
  m = /^\/admin\/authorities\/([^/]+)\/research$/.exec(apiPath);
  if (method === "GET" && m) {
    const authSlug = m[1];
    if (authSlug !== "provincetown") {
      await empty(route, 404);
      return;
    }
    const researchState = {
      townGeoid: "2500155500",
      slug: "provincetown",
      sourceChangedAt: null,
      sourceChangeReason: null,
      researchRequestedAt: null,
    };
    await json(route, {
      authority: {
        name: "Provincetown Harbor",
        slug: "provincetown",
        active: true,
        isCustomer: true,
        tenantId: IDS.provincetownTenantId,
        primaryColor: "#0ea5e9",
        logoUrl: null,
        townGeoid: "2500155500",
        townName: "Provincetown",
        state: "MA",
        censusKind: "town",
        coastal: true,
        hidden: false,
        website: state.townWebsite["2500155500"] ?? "https://www.provincetown-ma.gov",
        officialDomain: "provincetown-ma.gov",
        tier: "standard",
        transactionFeeCents: 0,
        features: {
          chart: true,
          townSheet: true,
          messaging: true,
          waitlists: true,
          permits: true,
        },
        researchStatus: "up_to_date",
        needsReviewCount: 0,
        lastResearchedAt: "2026-12-01T00:00:00Z",
        researchState,
      },
      municipality: {
        ...state.municipalities[0],
        admins: [
          {
            id: IDS.adminUser,
            email: "harbormaster@provincetown-ma.gov",
            phone: "+15085550100",
            role: "admin",
            status: "active",
            displayName: "Harbormaster Alex",
            emailVerified: true,
            vesselCount: 0,
            photoUpdatedAt: null,
            twoFactorKinds: [],
          },
        ],
        location: {
          centerLat: START_VIEW.centerLat,
          centerLng: START_VIEW.centerLng,
          zoom: START_VIEW.defaultZoom,
        },
        town: {
          geoid: "2500155500",
          name: "Provincetown",
          state: "MA",
          suggestedSlug: "provincetown",
          website: state.townWebsite["2500155500"] ?? "https://www.provincetown-ma.gov",
        },
      },
      approvedFacts: [],
      proposedFacts: [],
      fields: [],
      proposedFields: [],
      settings: {
        autoApproveEnabled: false,
        autoApproveThreshold: 0.9,
        updatedAt: "2026-12-01T00:00:00Z",
        updatedByEmail: "platform@pierkeeper.com",
      },
      auditLog: [],
    });
    return;
  }
  m = /^\/admin\/authorities\/([^/]+)\/sources$/.exec(apiPath);
  if (method === "GET" && m) {
    if (m[1] !== "provincetown") {
      await empty(route, 404);
      return;
    }
    await json(route, {
      townGeoid: "2500155500",
      state: {
        townGeoid: "2500155500",
        slug: "provincetown",
        sourceChangedAt: null,
        sourceChangeReason: null,
        researchRequestedAt: null,
      },
      sources: [],
    });
    return;
  }
  if (method === "GET" && apiPath === "/admin/platform/people") {
    const filter = query.get("filter") ?? "";
    const q = (query.get("q") ?? "").trim().toLowerCase();
    const pageNum = Math.max(1, Number(query.get("page") ?? 1));
    const filtered = state.platformPeople.filter((p) => {
      if (filter === "super_users" && !p.superUser) return false;
      if (q) {
        const hay = `${String(p.name ?? "")} ${String(p.email ?? "")}`.toLowerCase();
        if (!hay.includes(q)) return false;
      }
      return true;
    });
    await json(route, {
      accounts: filtered,
      total: filtered.length,
      page: pageNum,
      pageSize: 25,
    });
    return;
  }
  if (method === "GET" && apiPath === "/admin/platform/two-factor") {
    await json(route, []);
    return;
  }
  if (method === "GET" && apiPath === "/admin/compliance/overview") {
    await json(route, {
      today: "2026-12-16",
      items: [
        {
          key: "program-review",
          area: "program",
          title: "Annual security program review",
          state: "ok",
          action: "",
          link: "/console/compliance/program",
          dueOn: "2027-12-16",
        },
      ],
    });
    return;
  }
  if (method === "GET" && apiPath === "/admin/compliance/program") {
    await json(route, state.complianceProgram);
    return;
  }
  if (method === "PUT" && apiPath === "/admin/compliance/program") {
    const body = parseJsonBody(route);
    Object.assign(state.complianceProgram, body);
    await json(route, state.complianceProgram);
    return;
  }
  if (method === "PUT" && apiPath === "/admin/compliance/emails") {
    const body = parseJsonBody(route);
    state.complianceProgram.emailsEnabled = Boolean(body.enabled);
    await json(route, state.complianceProgram);
    return;
  }
  if (method === "POST" && apiPath === "/admin/compliance/reviews") {
    const body = parseJsonBody(route);
    const review = {
      id: `rev-${Date.now()}`,
      reviewedOn: String(body.reviewedOn ?? "2026-12-16"),
      reviewedBy: { id: IDS.superUser, name: "Platform Superuser", email: "platform@pierkeeper.com" },
      answers: (body.answers as Record<string, boolean>) ?? {},
      notes: String(body.notes ?? ""),
      nextReviewOn: String(body.nextReviewOn ?? "2027-12-16"),
    };
    const reviews = Array.isArray(state.complianceProgram.reviews) ? state.complianceProgram.reviews : [];
    state.complianceProgram.reviews = [review, ...reviews];
    state.complianceProgram.nextReviewOn = review.nextReviewOn;
    await json(route, state.complianceProgram);
    return;
  }
  if (method === "GET" && apiPath === "/admin/tracker/api-keys") {
    await json(route, state.trackerApiKeys);
    return;
  }
  if (method === "POST" && apiPath === "/admin/tracker/api-keys") {
    const body = parseJsonBody(route);
    const key = {
      id: `key-${Date.now()}`,
      name: String(body.name ?? "Agent key"),
      scope: body.scope === "research" ? "research" : "tracker",
      hint: "1234",
      createdByName: "Platform Superuser",
      createdAt: new Date().toISOString(),
    };
    state.trackerApiKeys.push(key);
    await json(route, { key, token: "pk_e2e_test_1234" }, 201);
    return;
  }
  m = /^\/admin\/tracker\/api-keys\/([^/]+)\/revoke$/.exec(apiPath);
  if (method === "POST" && m) {
    const key = state.trackerApiKeys.find((k) => k.id === m![1]);
    if (!key) {
      await empty(route, 404);
      return;
    }
    key.revokedAt = new Date().toISOString();
    key.revokedByName = "Platform Superuser";
    await json(route, key);
    return;
  }
  if (method === "GET" && apiPath === "/admin/tracker/email-settings") {
    await json(route, {
      emailsEnabled: false,
      newItems: false,
      newComments: false,
    });
    return;
  }
  if (method === "GET" && apiPath === "/admin/tracker/github/status") {
    await json(route, {
      configured: true,
      webhookConfigured: true,
      repo: "Town-of-Provincetown/pierkeeper",
      lastSyncedAt: "2026-12-16T00:00:00Z",
      issuesSynced: state.trackerItems.length,
      prsSynced: 0,
    });
    return;
  }
  if (method === "GET" && apiPath === "/admin/tracker/github/pull-requests") {
    await json(route, []);
    return;
  }
  if (method === "GET" && apiPath === "/admin/tracker/charts") {
    await json(route, {
      asOfDate: "2026-12-16",
      generatedAt: "2026-12-16T00:00:00Z",
      range: "90d",
      scope: "P1",
      keepEffectivePriority: true,
      burnup: {
        series: [{ date: "2026-12-16", scope: 1, reviewPlus: 0, done: 0 }],
        summary: {
          scope: 1,
          reviewPlus: 0,
          done: 0,
          inReview: 0,
          remainingToBuild: 1,
          remainingToMerge: 1,
          doneLast28Days: 0,
          weeklyPace: 0,
        },
      },
      columnAging: {
        columns: ["backlog", "ready", "in_progress", "in_review", "done"].map((column) => ({
          column,
          count: column === "in_progress" ? 1 : 0,
          medianDays: 0,
          oldestDays: 0,
          oldestItems: [],
        })),
        done14d: { column: "done", count: 0, medianDays: 0, oldestDays: 0, oldestItems: [] },
      },
      cumulativeFlow: [{ date: "2026-12-16", backlog: 0, ready: 0, inProgress: 1, inReview: 0, done: 0, doneInRange: 0 }],
    });
    return;
  }
  if (method === "GET" && apiPath === "/admin/tracker/items") {
    const statusFilter = query.get("status") ?? "";
    const sourceFilter = query.get("source") ?? "";
    const kindFilter = query.get("kind") ?? "";
    const priorityFilter = query.get("priority") ?? "";
    const areaFilter = query.get("area") ?? "";
    const q = (query.get("q") ?? "").trim().toLowerCase();
    const filtered = state.trackerItems.filter((it) => {
      if (statusFilter === "open") {
        if (["done", "will_not_do", "duplicate"].includes(String(it.status))) return false;
      } else if (statusFilter && statusFilter !== "all") {
        if (it.status !== statusFilter) return false;
      }
      if (sourceFilter === "github" && it.source !== "github") return false;
      if (sourceFilter === "other" && it.source === "github") return false;
      if (kindFilter && it.kind !== kindFilter) return false;
      if (priorityFilter && it.priority !== priorityFilter) return false;
      if (areaFilter && !(Array.isArray(it.areas) && it.areas.includes(areaFilter))) return false;
      if (q && !String(it.title ?? "").toLowerCase().includes(q) && !`#${it.number}`.includes(q)) return false;
      return true;
    });
    await json(route, filtered);
    return;
  }
  m = /^\/admin\/tracker\/items\/(\d+)\/timeline$/.exec(apiPath);
  if (method === "GET" && m) {
    const item = state.trackerItems.find((x) => Number(x.number) === Number(m![1]));
    if (!item) {
      await empty(route, 404);
      return;
    }
    await json(route, [
      {
        id: `99999999-9999-4999-8999-10000000${String(item.number).padStart(4, "0")}`,
        type: "created",
        at: "2026-12-01T00:00:00Z",
        actorName: String(item.reporterName ?? "pete@pierkeeper.com"),
        mine: false,
        changes: [],
      },
    ]);
    return;
  }
  m = /^\/admin\/tracker\/items\/(\d+)$/.exec(apiPath);
  if (method === "GET" && m) {
    const item = state.trackerItems.find((x) => Number(x.number) === Number(m![1]));
    if (!item) {
      await empty(route, 404);
      return;
    }
    await json(route, item);
    return;
  }

  // Catch-all: record unexpected API route and fail loudly so nothing leaks to :8080
  state.unhandledApiRequests.push(`${method} ${url.pathname}`);
  await json(route, { message: `Unhandled mock API route: ${method} ${url.pathname}` }, 500);
}

async function installEnvBannerTransform(page: Page, origin: string): Promise<void> {
  await page.route(
    (url) =>
      url.origin === origin &&
      !url.pathname.includes("/api/") &&
      !/\.(?:js|mjs|css|woff2|pbf|png|svg|pmtiles|json|ico|map)$/i.test(url.pathname),
    async (route) => {
      if (route.request().resourceType() !== "document") {
        await route.continue();
        return;
      }
      const res = await route.fetch();
      const ct = res.headers()["content-type"] ?? "";
      if (!ct.includes("text/html")) {
        await route.fulfill({ response: res });
        return;
      }
      const html = injectEnvBannerHtml(await res.text());
      await route.fulfill({ response: res, body: html });
    },
  );
}

export const test = base.extend<ConsoleAppOptions & { consoleApp: ConsoleAppHandle }>({
  persona: ["admin", { option: true }],
  envBanner: [false, { option: true }],
  reducedTransparency: [null, { option: true }],

  consoleApp: [
    async ({ page, baseURL, persona, envBanner, reducedMotion, reducedTransparency }, use) => {
      const origin = new URL(baseURL ?? "http://127.0.0.1:4179").origin;
      const state = createMockState(persona);
      const pageErrors: string[] = [];
      const consoleErrors: string[] = [];
      const tracker: HttpErrorTracker = {
        expectedExact: [],
        expectedRules: [],
      };

      page.on("pageerror", (err) => {
        pageErrors.push(err.message);
      });
      page.on("console", (msg) => {
        if (msg.type() !== "error") return;
        const text = msg.text();
        const resMatch = /^Failed to load resource: the server responded with a status of (\d+)\b/.exec(text);
        if (resMatch) {
          const status = Number(resMatch[1]);
          const locUrl = msg.location().url;
          const exactIdx = tracker.expectedExact.findIndex(
            (entry) => entry.status === status && entry.url === locUrl,
          );
          if (exactIdx !== -1) {
            tracker.expectedExact.splice(exactIdx, 1);
            return;
          }
          const ruleHit = tracker.expectedRules.some(
            (rule) => rule.status === status && locUrl.includes(rule.urlSubstring),
          );
          if (ruleHit) {
            return;
          }
        }
        consoleErrors.push(text);
      });

      if (envBanner) {
        await installEnvBannerTransform(page, origin);
      }

      await page.route("**/api/**", (route) => dispatchApiRoute(route, state, tracker));
      await installAssetStubs(page);

      if (reducedTransparency || reducedMotion === "reduce") {
        await emulateAccessibilityMedia(page, {
          reducedMotion: reducedMotion ?? undefined,
          reducedTransparency: reducedTransparency ?? undefined,
        });
      }

      const handle: ConsoleAppHandle = {
        state,
        pageErrors,
        consoleErrors,
        unhandledApiRequests: state.unhandledApiRequests,
        setPersona: (next) => {
          state.persona = next;
        },
        allowExpectedHttpError: (status, urlSubstring) => {
          tracker.expectedRules.push({ status, urlSubstring });
        },
        gotoTown: async (subPath = "/") => {
          const normalized = subPath === "/" ? "/" : subPath.startsWith("/") ? subPath : `/${subPath}`;
          await page.goto(`${origin}/provincetown${normalized}`);
        },
        gotoApex: async (subPath = "/") => {
          const normalized = subPath.startsWith("/") ? subPath : `/${subPath}`;
          await page.goto(`${origin}${normalized}`);
        },
      };

      await use(handle);

      expect(state.unhandledApiRequests, "unhandled API requests").toEqual([]);
      expect(pageErrors, "uncaught page errors").toEqual([]);
      expect(consoleErrors, "browser console errors").toEqual([]);
    },
    { auto: true },
  ],
});

export { expect };
