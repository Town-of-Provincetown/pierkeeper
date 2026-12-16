import fs from "node:fs";
import path from "node:path";
import type { Page, TestInfo } from "@playwright/test";
import { test, expect, titlePattern, waitForTitle } from "./fixtures";

// Read-only responsive and #151 verification checks at 1440x900 and 390x844.
// Safe on staging, PR review environments, and production (compatible with .github/workflows/smoke.yml).

const rawTenant = process.env.SMOKE_TENANT_URL?.trim().replace(/\/+$/, "") ?? "";
const rawApex = process.env.SMOKE_APEX_URL?.trim().replace(/\/+$/, "") ?? "";
const apexUrl = rawApex || (rawTenant ? safeOrigin(rawTenant) : "");
const smokeEmail = process.env.SMOKE_EMAIL?.trim() ?? "";
const smokePassword = process.env.SMOKE_PASSWORD?.trim() ?? "";
const testLoginCode = process.env.GH151_TEST_LOGIN_CODE?.trim() ?? "";
const screenshotDir = process.env.E2E_SCREENSHOT_DIR?.trim() ?? "";
const reportJsonPath = process.env.E2E_REPORT_JSON?.trim() ?? "";
const strictTouchTargets =
  process.env.GH151_STRICT_TOUCH_TARGETS === "1" ||
  process.env.GH151_STRICT_TOUCH_TARGETS === "true";

const VIEWPORTS = [
  { name: "1440x900", width: 1440, height: 900 },
  { name: "390x844", width: 390, height: 844 },
] as const;

type ViewportName = (typeof VIEWPORTS)[number]["name"];

interface TouchTargetViolation {
  selector: string;
  tag: string;
  text: string;
  ariaLabel: string;
  width: number;
  height: number;
  category: "baselineShell" | "gh151Owned";
}

interface ViewportMetrics {
  finalUrl: string;
  httpStatus: number;
  title: string;
  scrollWidth: number;
  innerWidth: number;
  horizontalOverflow: boolean;
  nestedForms: number;
  pageErrors: string[];
  serverErrors: string[];
  unexpectedConsoleErrors: string[];
  allowlistedConsoleErrors: string[];
  touchTargetCount: number;
  baselineSmallTargets: TouchTargetViolation[];
  gh151SmallTargets: TouchTargetViolation[];
  screenshotPath?: string;
}

interface RouteReport {
  route: string;
  group: "public" | "resident" | "admin";
  status: "passed" | "failed" | "skipped";
  skipReason?: string;
  viewports: Partial<Record<ViewportName, ViewportMetrics>>;
}

interface RunReport {
  generatedAt: string;
  tenantUrl: string;
  apexUrl: string;
  strictTouchTargets: boolean;
  authMode: "none" | "smoke_credentials" | "test_login";
  authRole: string | null;
  health: {
    apex?: { status: number; ok: boolean };
    tenant?: { status: number; ok: boolean };
    provincetownRedirect?: { status: number; location: string | null };
  };
  routes: RouteReport[];
}

interface RouteSpec {
  id: string;
  slug: string;
  group: "public" | "resident" | "admin";
  url: string;
  title: string | RegExp;
  isMap?: boolean;
  isWaitlistsPublic?: boolean;
  isAdminDirectory?: boolean;
  isAdminWaitlists?: boolean;
  requiredPermission?: string;
}

const report: RunReport = {
  generatedAt: new Date().toISOString(),
  tenantUrl: rawTenant,
  apexUrl,
  strictTouchTargets,
  authMode: "none",
  authRole: null,
  health: {},
  routes: [],
};

function safeOrigin(urlString: string): string {
  try {
    return new URL(urlString).origin;
  } catch {
    return "";
  }
}

function flushReport(): void {
  if (!reportJsonPath) return;
  fs.mkdirSync(path.dirname(reportJsonPath), { recursive: true });
  let merged: RunReport = {
    generatedAt: new Date().toISOString(),
    tenantUrl: report.tenantUrl,
    apexUrl: report.apexUrl,
    strictTouchTargets: report.strictTouchTargets,
    authMode: report.authMode,
    authRole: report.authRole,
    health: { ...report.health },
    routes: [...report.routes],
  };

  if (fs.existsSync(reportJsonPath)) {
    try {
      const prev = JSON.parse(fs.readFileSync(reportJsonPath, "utf8")) as Partial<RunReport>;
      merged.health = { ...(prev.health ?? {}), ...report.health };
      if (report.authMode === "none" && prev.authMode && prev.authMode !== "none") {
        merged.authMode = prev.authMode;
      }
      if (!report.authRole && prev.authRole) {
        merged.authRole = prev.authRole;
      }
      const byKey = new Map<string, RouteReport>();
      for (const r of prev.routes ?? []) {
        byKey.set(`${r.group}:${r.route}`, r);
      }
      for (const r of report.routes) {
        byKey.set(`${r.group}:${r.route}`, r);
      }
      merged.routes = Array.from(byKey.values());
    } catch {
      // Fall back to current in-memory snapshot if previous file was incomplete.
    }
  }

  fs.writeFileSync(reportJsonPath, `${JSON.stringify(merged, null, 2)}\n`, "utf8");
}

function upsertRouteReport(entry: RouteReport): void {
  const idx = report.routes.findIndex((r) => r.route === entry.route && r.group === entry.group);
  if (idx >= 0) {
    report.routes[idx] = entry;
  } else {
    report.routes.push(entry);
  }
  flushReport();
}

function isAllowlistedConsoleError(
  text: string,
  locationUrl: string,
  route: RouteSpec,
): boolean {
  let host = "";
  let pathname = "";
  if (locationUrl) {
    try {
      const u = new URL(locationUrl);
      host = u.hostname;
      pathname = u.pathname;
    } catch {
      // Fall through to non-allowlisted.
    }
  }
  // External Sentry ingestion errors (403/429 in sandbox or preview builds).
  if (/(^|\.)sentry\.io$/i.test(host) || /sentry\.io/i.test(text)) {
    return true;
  }
  // Expected anonymous 401 when probing session state on public pages.
  if (
    route.group === "public" &&
    pathname.endsWith("/api/v1/auth/me") &&
    /\b401\b/.test(text)
  ) {
    return true;
  }
  // Expected 404 on /waitlists when public waitlists are disabled for the town.
  if (
    route.isWaitlistsPublic &&
    pathname.endsWith("/api/v1/public/waitlists") &&
    /\b404\b/.test(text)
  ) {
    return true;
  }
  return false;
}

async function resolveCanonicalTenantUrl(
  request: Page["request"],
  tenantUrl: string,
): Promise<string> {
  const trimmed = tenantUrl.replace(/\/+$/, "");
  if (!trimmed) return "";
  try {
    const base = new URL(trimmed);
    const res = await request.get(trimmed, { maxRedirects: 0 });
    if (res.status() === 301 || res.status() === 308) {
      const location = res.headers()["location"];
      if (location) {
        const resolved = new URL(location, base);
        if (resolved.origin === base.origin && resolved.pathname !== "/login") {
          return resolved.toString().replace(/\/+$/, "");
        }
      }
    }
  } catch {
    // Fall back to the configured tenant URL when redirect resolution fails.
  }
  return trimmed;
}

async function auditTouchTargets(
  page: Page,
): Promise<{ total: number; baseline: TouchTargetViolation[]; gh151: TouchTargetViolation[] }> {
  return page.evaluate(() => {
    const selector =
      'a, button, input:not([type="hidden"]), select, textarea, [role="button"], [role="tab"], [role="checkbox"], [role="radio"], summary';
    const elements = Array.from(document.querySelectorAll<HTMLElement>(selector));
    const baseline: TouchTargetViolation[] = [];
    const gh151: TouchTargetViolation[] = [];
    let total = 0;

    const describe = (el: HTMLElement): string => {
      const tag = el.tagName.toLowerCase();
      if (el.id) return `${tag}#${el.id}`;
      const testId = el.getAttribute("data-testid");
      if (testId) return `${tag}[data-testid="${testId}"]`;
      const cls =
        typeof el.className === "string"
          ? el.className
              .trim()
              .split(/\s+/)
              .filter(Boolean)
              .slice(0, 3)
              .join(".")
          : "";
      return cls ? `${tag}.${cls}` : tag;
    };

    const gh151OwnerSelector =
      '[data-gh151], [data-testid*="related-people"], [data-testid*="tackle"], [data-testid*="documents-box"], [data-testid*="export-dialog"], [data-testid*="bulk-action"], [data-testid*="mooring"], [data-testid*="message-composer"], [role="dialog"]';

    const isGH151Control = (el: HTMLElement): boolean => {
      return Boolean(el.closest(gh151OwnerSelector));
    };

    const viewportWidth = document.documentElement.clientWidth || window.innerWidth;

    for (const el of elements) {
      const style = window.getComputedStyle(el);
      if (
        style.display === "none" ||
        style.visibility === "hidden" ||
        Number.parseFloat(style.opacity) === 0
      ) {
        continue;
      }
      if (el.closest('[aria-hidden="true"], [inert]')) {
        continue;
      }
      const rect = el.getBoundingClientRect();
      if (rect.width <= 0 || rect.height <= 0) continue;
      // Keep auditing vertically below-the-fold controls on scrollable mobile pages,
      // while skipping elements clipped above the top edge or off-canvas horizontally.
      if (rect.bottom <= 0 || rect.right <= 0 || rect.left >= viewportWidth) {
        continue;
      }
      total++;
      if (rect.width < 43.5 || rect.height < 43.5) {
        const category: "baselineShell" | "gh151Owned" = isGH151Control(el)
          ? "gh151Owned"
          : "baselineShell";
        const item: TouchTargetViolation = {
          selector: describe(el),
          tag: el.tagName.toLowerCase(),
          text: (el.innerText || el.textContent || "").trim().slice(0, 50),
          ariaLabel: (el.getAttribute("aria-label") || "").trim().slice(0, 60),
          width: Math.round(rect.width * 10) / 10,
          height: Math.round(rect.height * 10) / 10,
          category,
        };
        if (category === "gh151Owned") {
          gh151.push(item);
        } else {
          baseline.push(item);
        }
      }
    }

    return { total, baseline, gh151 };
  });
}

async function verifyRouteAtViewports(
  page: Page,
  route: RouteSpec,
  testInfo: TestInfo,
): Promise<RouteReport> {
  const entry: RouteReport = {
    route: route.id,
    group: route.group,
    status: "passed",
    viewports: {},
  };

  try {
    for (const vp of VIEWPORTS) {
      await page.setViewportSize({ width: vp.width, height: vp.height });

      const pageErrors: string[] = [];
      const serverErrors: string[] = [];
      const unexpectedConsoleErrors: string[] = [];
      const allowlistedConsoleErrors: string[] = [];

      const onPageError = (err: Error) => pageErrors.push(err.message);
      const onResponse = (res: { status: () => number; url: () => string }) => {
        if (res.status() >= 500) {
          serverErrors.push(`${res.status()} ${res.url()}`);
        }
      };
      const onConsole = (msg: {
        type: () => string;
        text: () => string;
        location: () => { url: string };
      }) => {
        if (msg.type() !== "error") return;
        const text = msg.text();
        const locUrl = msg.location()?.url ?? "";
        if (isAllowlistedConsoleError(text, locUrl, route)) {
          allowlistedConsoleErrors.push(locUrl ? `${text} (${locUrl})` : text);
        } else {
          unexpectedConsoleErrors.push(locUrl ? `${text} (${locUrl})` : text);
        }
      };

      page.on("pageerror", onPageError);
      page.on("response", onResponse);
      page.on("console", onConsole);

      try {
        // Never use waitUntil: "networkidle" (external OSM map tiles stay in flight).
        const response = await page.goto(route.url, { waitUntil: "load" });
        const httpStatus = response?.status() ?? 0;
        expect(httpStatus, `${route.id} HTTP status at ${vp.name}`).toBeGreaterThanOrEqual(200);
        expect(httpStatus, `${route.id} HTTP status at ${vp.name}`).toBeLessThan(400);

        await waitForTitle(page, route.title);
        const title = await page.title();
        expect(title.trim().length, `${route.id} non-empty <title>`).toBeGreaterThan(0);
        expect(title, `${route.id} <title> pattern`).toMatch(titlePattern(route.title));

        if (route.isMap) {
          await expect(page.locator(".maplibregl-canvas")).toBeVisible();
        } else {
          await expect(page.locator("main, h1, form, #root").first()).toBeVisible();
        }

        // Brief settle for async layout/font hydration without waiting on external map tiles.
        await page.waitForTimeout(350);

        const layout = await page.evaluate(() => ({
          scrollWidth: document.documentElement.scrollWidth,
          innerWidth: window.innerWidth,
          nestedForms: document.querySelectorAll("form form").length,
        }));

        const touch =
          vp.width <= 400
            ? await auditTouchTargets(page)
            : { total: 0, baseline: [], gh151: [] };

        let savedShot: string | undefined;
        if (screenshotDir) {
          fs.mkdirSync(screenshotDir, { recursive: true });
          const filePath = path.join(screenshotDir, `${route.slug}-${vp.name}.png`);
          await page.screenshot({ path: filePath, fullPage: false, animations: "disabled" });
          savedShot = filePath;
        }

        entry.viewports[vp.name] = {
          finalUrl: page.url(),
          httpStatus,
          title,
          scrollWidth: layout.scrollWidth,
          innerWidth: layout.innerWidth,
          horizontalOverflow: layout.scrollWidth > layout.innerWidth + 1,
          nestedForms: layout.nestedForms,
          pageErrors,
          serverErrors,
          unexpectedConsoleErrors,
          allowlistedConsoleErrors,
          touchTargetCount: touch.total,
          baselineSmallTargets: touch.baseline,
          gh151SmallTargets: touch.gh151,
          screenshotPath: savedShot,
        };

        if (vp.width <= 400) {
          testInfo.annotations.push({
            type: "touch-targets-390px",
            description: `${route.id}: baseline<44px=${touch.baseline.length}/${touch.total}, gh151<44px=${touch.gh151.length}`,
          });
        }

        expect(
          layout.scrollWidth,
          `${route.id} horizontal overflow at ${vp.name} (${layout.scrollWidth}px > ${layout.innerWidth}px)`,
        ).toBeLessThanOrEqual(layout.innerWidth + 1);
        expect(layout.nestedForms, `${route.id} nested <form> at ${vp.name}`).toBe(0);
        expect(pageErrors, `${route.id} pageerrors at ${vp.name}`).toEqual([]);
        expect(serverErrors, `${route.id} >=500 responses at ${vp.name}`).toEqual([]);
        expect(unexpectedConsoleErrors, `${route.id} unexpected console errors at ${vp.name}`).toEqual(
          [],
        );

        // #151 admin directory mobile invariants at 390x844: hide desktop selection, bulk bar, Export CSV.
        if (route.isAdminDirectory && vp.width <= 400) {
          const visibleRowCheckboxes = await page
            .locator('input[type="checkbox"][aria-label^="Select "]')
            .evaluateAll((els) =>
              els.filter((el) => {
                const r = el.getBoundingClientRect();
                const s = window.getComputedStyle(el);
                return r.width > 0 && r.height > 0 && s.display !== "none" && s.visibility !== "hidden";
              }).length,
            );
          expect(
            visibleRowCheckboxes,
            `${route.id} desktop selection checkboxes must be hidden on 390x844`,
          ).toBe(0);

          const visibleExportButtons = await page
            .getByRole("button", { name: /^Export( CSV)?$/i })
            .evaluateAll((els) =>
              els.filter((el) => {
                const r = el.getBoundingClientRect();
                const s = window.getComputedStyle(el);
                return r.width > 0 && r.height > 0 && s.display !== "none" && s.visibility !== "hidden";
              }).length,
            );
          expect(
            visibleExportButtons,
            `${route.id} desktop Export CSV button must be hidden on 390x844`,
          ).toBe(0);

          const visibleBulkBar = await page
            .locator('[role="status"]')
            .evaluateAll((els) =>
              els.filter((el) => {
                const txt = (el.textContent || "").toLowerCase();
                if (!txt.includes("selected")) return false;
                const r = el.getBoundingClientRect();
                const s = window.getComputedStyle(el);
                return r.width > 0 && r.height > 0 && s.display !== "none" && s.visibility !== "hidden";
              }).length,
            );
          expect(
            visibleBulkBar,
            `${route.id} desktop bulk action bar must be hidden on 390x844`,
          ).toBe(0);
        }

        // #478 waitlist seasonal renewal gate: "Ask to renew" must remain strictly absent.
        if (route.isAdminWaitlists) {
          await expect(
            page.getByRole("button", { name: /ask to renew/i }),
            "#478 Ask to renew must remain unavailable on /console/waitlists",
          ).toHaveCount(0);
        }

        if (vp.width <= 400) {
          expect(
            touch.gh151,
            `${route.id} #151 interactive controls below 44px at 390x844`,
          ).toEqual([]);
          if (strictTouchTargets) {
            expect(
              touch.baseline,
              `${route.id} strict touch-target mode flagged baseline controls below 44px at 390x844`,
            ).toEqual([]);
          }
        }
      } finally {
        page.off("pageerror", onPageError);
        page.off("response", onResponse);
        page.off("console", onConsole);
      }
    }
  } catch (err) {
    entry.status = "failed";
    upsertRouteReport(entry);
    throw err;
  }

  upsertRouteReport(entry);
  return entry;
}

const RESIDENT_ROUTES: Omit<RouteSpec, "url">[] = [
  { id: "/account", slug: "resident-account", group: "resident", title: "My account" },
  { id: "/account/messages", slug: "resident-messages", group: "resident", title: "Messages" },
];

const ADMIN_ROUTES: Omit<RouteSpec, "url">[] = [
  {
    id: "/console/users",
    slug: "admin-users",
    group: "admin",
    title: "People",
    isAdminDirectory: true,
  },
  {
    id: "/console/vessels",
    slug: "admin-vessels",
    group: "admin",
    title: "All vessels",
    isAdminDirectory: true,
  },
  {
    id: "/console/moorings",
    slug: "admin-moorings",
    group: "admin",
    title: "Moorings",
    isAdminDirectory: true,
  },
  {
    id: "/console/areas",
    slug: "admin-areas",
    group: "admin",
    title: "Fields & areas",
    isAdminDirectory: true,
  },
  {
    id: "/console/permits",
    slug: "admin-permits",
    group: "admin",
    title: "Permits & applications",
    isAdminDirectory: true,
  },
  {
    id: "/console/waitlists",
    slug: "admin-waitlists",
    group: "admin",
    title: "Waitlists",
    isAdminDirectory: true,
    isAdminWaitlists: true,
  },
  {
    id: "/console/messages/new",
    slug: "admin-messages-new",
    group: "admin",
    title: "New message",
    requiredPermission: "messages.send",
  },
];

function recordSkippedRoutes(
  routes: Omit<RouteSpec, "url">[],
  reason: string,
): void {
  for (const r of routes) {
    upsertRouteReport({
      route: r.id,
      group: r.group,
      status: "skipped",
      skipReason: reason,
      viewports: {},
    });
  }
}

test.describe("GH151 responsive & staging verification", () => {
  test.afterAll(() => {
    flushReport();
  });

  test("health endpoints and canonical town redirect pass", async ({ request }) => {
    test.skip(!rawTenant, "SMOKE_TENANT_URL is not set");

    if (apexUrl) {
      const apexRes = await request.get(`${apexUrl}/api/v1/health`);
      const apexBody = (await apexRes.json()) as {
        status?: string;
        database?: boolean;
        postgis?: boolean;
      };
      const apexOk =
        apexRes.status() === 200 &&
        apexBody.status === "ok" &&
        apexBody.database === true &&
        apexBody.postgis === true;
      report.health.apex = { status: apexRes.status(), ok: apexOk };
      flushReport();
      expect(apexRes.status()).toBe(200);
      expect(apexBody).toMatchObject({ status: "ok", database: true, postgis: true });
    }

    const tenantRes = await request.get(`${rawTenant}/api/v1/health`);
    const tenantBody = (await tenantRes.json()) as {
      status?: string;
      database?: boolean;
      postgis?: boolean;
    };
    const tenantOk =
      tenantRes.status() === 200 &&
      tenantBody.status === "ok" &&
      tenantBody.database === true &&
      tenantBody.postgis === true;
    report.health.tenant = { status: tenantRes.status(), ok: tenantOk };
    flushReport();
    expect(tenantRes.status()).toBe(200);
    expect(tenantBody).toMatchObject({ status: "ok", database: true, postgis: true });

    // Verify canonical /provincetown -> /provincetown-ma 308 redirect when targeting /provincetown.
    if (/\/provincetown$/.test(rawTenant)) {
      const redirectRes = await request.get(rawTenant, { maxRedirects: 0 });
      const loc = redirectRes.headers()["location"] ?? null;
      report.health.provincetownRedirect = { status: redirectRes.status(), location: loc };
      flushReport();
      expect(redirectRes.status()).toBe(308);
      expect(loc).toMatch(/\/provincetown-ma\/?$/);
    }
  });

  const publicRouteDefs: Array<Omit<RouteSpec, "url"> & { buildUrl: () => string }> = [
    {
      id: "/",
      slug: "public-landing",
      group: "public",
      buildUrl: () => `${apexUrl}/`,
      title: /PierKeeper/,
    },
    {
      id: "/login",
      slug: "public-login",
      group: "public",
      buildUrl: () => `${apexUrl}/login`,
      title: "Sign in",
    },
    {
      id: "<tenant>",
      slug: "public-harbor-map",
      group: "public",
      buildUrl: () => rawTenant,
      title: "Harbor map",
      isMap: true,
    },
    {
      id: "<tenant>/apply",
      slug: "public-apply",
      group: "public",
      buildUrl: () => `${rawTenant}/apply`,
      title: "Apply for a permit",
    },
    {
      id: "<tenant>/waitlists",
      slug: "public-waitlists",
      group: "public",
      buildUrl: () => `${rawTenant}/waitlists`,
      title: "Public waitlists",
      isWaitlistsPublic: true,
    },
    {
      id: "<tenant>/available",
      slug: "public-available",
      group: "public",
      buildUrl: () => `${rawTenant}/available`,
      title: "What's available",
    },
  ];

  for (const def of publicRouteDefs) {
    test(`public route ${def.id} passes at 1440x900 and 390x844`, async ({
      page,
      errors,
    }, testInfo) => {
      void errors;
      test.skip(!rawTenant, "SMOKE_TENANT_URL is not set");
      if ((def.id === "/" || def.id === "/login") && !apexUrl) {
        test.skip(true, "SMOKE_APEX_URL is not set");
      }
      await verifyRouteAtViewports(page, { ...def, url: def.buildUrl() }, testInfo);
    });
  }

  test("authenticated resident and #151 admin routes (or honest auth-gated skip)", async ({
    page,
    errors,
  }, testInfo) => {
    void errors;
    test.setTimeout(180_000);
    test.skip(!rawTenant || !apexUrl, "SMOKE_TENANT_URL or SMOKE_APEX_URL is not set");

    const tenantBase = await resolveCanonicalTenantUrl(page.request, rawTenant);
    let signedIn = false;

    if (smokeEmail && smokePassword) {
      report.authMode = "smoke_credentials";
      await page.goto(`${apexUrl}/login`, { waitUntil: "load" });
      await waitForTitle(page, "Sign in");
      await page.getByLabel("Email").fill(smokeEmail);
      await page.getByLabel("Password").fill(smokePassword);
      await page.getByRole("button", { name: "Sign in" }).click();
      await expect(page).not.toHaveURL(/\/login/);
      signedIn = true;
    } else if (testLoginCode) {
      const probe = await page.request.get(`${tenantBase}/api/v1/auth/test-login`);
      const probeBody = probe.ok()
        ? ((await probe.json()) as { enabled?: boolean })
        : { enabled: false };
      if (probeBody.enabled) {
        report.authMode = "test_login";
        const csrfRes = await page.request.get(`${tenantBase}/api/v1/auth/csrf`);
        const csrfBody = (await csrfRes.json()) as { token?: string };
        const headers = csrfBody.token ? { "X-CSRF-Token": csrfBody.token } : undefined;
        const unlockRes = await page.request.post(`${tenantBase}/api/v1/auth/test-login/unlock`, {
          data: { accessCode: testLoginCode },
          headers,
        });
        expect(unlockRes.status(), "test-login unlock").toBe(204);
        const usersRes = await page.request.get(`${tenantBase}/api/v1/auth/test-login/users`);
        expect(usersRes.status(), "test-login users").toBe(200);
        const users = (await usersRes.json()) as Array<{
          identityId: string;
          group?: string;
        }>;
        const chosen =
          users.find((u) => u.group === "admin") ??
          users.find((u) => /admin|staff|super/i.test(u.group ?? "")) ??
          users[0];
        expect(chosen, "at least one test-login user").toBeTruthy();
        const selectRes = await page.request.post(`${tenantBase}/api/v1/auth/test-login/select`, {
          data: { identityId: chosen.identityId },
          headers,
        });
        expect(selectRes.status(), "test-login select").toBe(200);
        signedIn = true;
      }
    }

    if (!signedIn) {
      const reason =
        "auth-gated (SMOKE_EMAIL/SMOKE_PASSWORD unset and test-login unavailable or GH151_TEST_LOGIN_CODE unset)";
      recordSkippedRoutes([...RESIDENT_ROUTES, ...ADMIN_ROUTES], reason);
      testInfo.annotations.push({ type: "auth-gated", description: reason });
      test.skip(true, reason);
      return;
    }

    // Verify signed-in role and permissions honestly before attempting admin console routes.
    const meRes = await page.request.get(`${tenantBase}/api/v1/auth/me`);
    expect(meRes.status(), "GET /api/v1/auth/me").toBe(200);
    const me = (await meRes.json()) as {
      role?: string;
      isPlatformAdmin?: boolean;
      permissions?: string[];
    };
    const isAdmin = me.role === "admin" || me.isPlatformAdmin === true;
    report.authRole = me.isPlatformAdmin ? "platform_admin" : (me.role?.trim() || "none");
    flushReport();

    for (const r of RESIDENT_ROUTES) {
      await verifyRouteAtViewports(page, { ...r, url: `${tenantBase}${r.id}` }, testInfo);
    }

    if (!isAdmin) {
      const roleReason = `role-gated (signed-in account role is "${report.authRole}", not admin)`;
      recordSkippedRoutes(ADMIN_ROUTES, roleReason);
      testInfo.annotations.push({ type: "role-gated", description: roleReason });
      return;
    }

    const permissions = Array.isArray(me.permissions) ? me.permissions : [];
    for (const r of ADMIN_ROUTES) {
      if (
        r.requiredPermission &&
        me.isPlatformAdmin !== true &&
        !permissions.includes(r.requiredPermission)
      ) {
        const permReason = `permission-gated (account lacks ${r.requiredPermission} permission)`;
        recordSkippedRoutes([r], permReason);
        testInfo.annotations.push({ type: "permission-gated", description: `${r.id}: ${permReason}` });
        continue;
      }
      await verifyRouteAtViewports(page, { ...r, url: `${tenantBase}${r.id}` }, testInfo);
    }
  });
});
