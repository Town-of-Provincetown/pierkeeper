import { expect, test } from "./fixtures";
import {
  clickChartCoord,
  getBreadcrumb,
  getConsoleLocators,
  getMapCanvasBox,
  getPrimaryChartCanvas,
  selectConsolePosition,
  waitForChartReady,
} from "./helpers";
import { IDS, MOORING_COORDS } from "./mockData";

test.describe("F8 Tier 1: Admin Chrome, Permissions, Superuser Apex, Offsets & Esc Layering", () => {
  test("[Tier 1] F8-T1-1 Admin chrome inside Console V2 (sidebar groups, quick links, NotificationBell, UniversalSearch)", async ({
    page,
    consoleApp,
  }) => {
    await consoleApp.gotoTown("/console/moorings");
    await waitForChartReady(page);

    const { shell } = getConsoleLocators(page);
    await expect(shell).toHaveAttribute("data-console-position", "half");
    const sidebar = page.locator('aside#admin-sidebar[aria-label="Admin pages"]');
    await expect(sidebar).toBeVisible();
    await expect(sidebar.getByRole("region", { name: "Helm Station", exact: true })).toBeVisible();
    await expect(sidebar.getByRole("region", { name: "Manifest", exact: true })).toBeVisible();
    await expect(sidebar.getByRole("link", { name: "Kayak racks", exact: true })).toBeVisible();
    await expect(sidebar.getByRole("region", { name: "Engine Room", exact: true })).toBeVisible();
    await expect(sidebar.getByRole("region", { name: "Platform", exact: true })).toHaveCount(0);
    await expect(sidebar.getByRole("region", { name: "Compliance", exact: true })).toHaveCount(0);
    await expect(sidebar.getByRole("region", { name: "Tracker", exact: true })).toHaveCount(0);

    await expect(page.getByRole("link", { name: "+ Issue a permit" })).toBeVisible();
    await expect(page.getByRole("link", { name: "+ Sell a Product" })).toBeVisible();

    await page.getByRole("button", { name: "Notifications, 1 to do" }).click();
    const bellRegion = page.getByRole("region", { name: "Harbor action items" });
    await expect(bellRegion).toBeVisible();
    await expect(bellRegion).toContainText("Review mooring application 2026-0041");
    await expect(bellRegion.getByRole("link", { name: /Open Desk/i })).toBeVisible();
    await page.keyboard.press("Escape");
    await expect(bellRegion).toBeHidden();

    await page.keyboard.press("ControlOrMeta+k");
    const searchDialog = page.getByRole("dialog", { name: "Universal search" });
    await expect(searchDialog).toBeVisible();
    const input = searchDialog.getByRole("combobox");
    await input.fill("M-114");
    await expect(
      searchDialog
        .getByRole("button", { name: /M-114/i })
        .or(searchDialog.getByRole("link", { name: /M-114/i }))
        .first(),
    ).toBeVisible();
    await input.press("Enter");

    await expect(page).toHaveURL(new RegExp(`/provincetown/console/moorings/${IDS.mooring114}$`));
    await expect(getPrimaryChartCanvas(page)).toBeVisible();
    expect(await page.locator('[data-testid="map-frame-park"] .maplibregl-canvas').count()).toBe(0);
  });

  test("[Tier 1] F8-T1-2 Permission gating hides + Sell a Product without sales.record and redirects /console/sell inside Console V2", async ({
    page,
    consoleApp,
  }) => {
    await page.route("**/api/v1/auth/me", async (route) => {
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({
          id: IDS.adminUser,
          email: "harbormaster@provincetown-ma.gov",
          role: "admin",
          realm: "tenant",
          displayName: "Harbormaster Alex",
          emailVerified: true,
          isPlatformAdmin: false,
          permissions: ["messages.send"],
          adminNavigationOrder: [],
          features: { insuranceExtraction: false },
        }),
      });
    });

    await consoleApp.gotoTown("/console/moorings");
    await waitForChartReady(page);
    const { shell } = getConsoleLocators(page);
    await expect(shell).toHaveAttribute("data-console-position", "half");
    await expect(page.getByRole("link", { name: "+ Issue a permit" })).toBeVisible();
    expect(await page.getByRole("link", { name: "+ Sell a Product" }).count()).toBe(0);
    await expect(page.locator("aside#admin-sidebar")).not.toContainText("Sell a Product");

    await consoleApp.gotoTown("/console/sell");
    await waitForChartReady(page);
    await expect(page).toHaveURL(/\/provincetown\/console\/permits\?tab=queue$/);
    await expect(shell).toHaveAttribute("data-console-position", "half");
    expect(await page.locator('[data-testid="map-frame-park"] .maplibregl-canvas').count()).toBe(0);
  });

  test("[Tier 1] F8-T1-3 Superuser apex /console/authorities opens inside Console V2 over live Region chart", async ({
    page,
    consoleApp,
  }) => {
    consoleApp.setPersona("super");
    await consoleApp.gotoApex("/");
    await waitForChartReady(page);

    const { shell, pill, grip } = getConsoleLocators(page);
    await expect(pill).toBeVisible();
    await expect(grip).toBeVisible();
    await expect(grip).toContainText("Console");

    await selectConsolePosition(page, "Half down");
    const sidebar = page.locator("aside#admin-sidebar");
    await expect(sidebar.getByRole("region", { name: "Platform", exact: true })).toBeVisible();
    await expect(sidebar.getByRole("region", { name: "Compliance", exact: true })).toBeVisible();
    await expect(sidebar.getByRole("region", { name: "Tracker", exact: true })).toBeVisible();
    await expect(sidebar.getByRole("region", { name: "Helm Station", exact: true })).toHaveCount(0);
    await expect(sidebar.getByRole("region", { name: "Manifest", exact: true })).toHaveCount(0);
    await expect(sidebar.getByRole("region", { name: "Engine Room", exact: true })).toHaveCount(0);
    expect(await page.getByRole("link", { name: "+ Issue a permit" }).count()).toBe(0);

    await sidebar.getByRole("link", { name: "Authority", exact: true }).click();
    await expect(page).toHaveURL(/\/console\/authorities$/);
    await expect(page.getByRole("heading", { level: 1, name: "Authority" })).toBeVisible();
    await expect(getPrimaryChartCanvas(page)).toBeVisible();
    expect(await page.locator('[data-testid="map-frame-park"] .maplibregl-canvas').count()).toBe(0);

    await page.getByRole("link", { name: "Provincetown Harbor" }).first().click();
    await expect(page).toHaveURL(/\/console\/authorities\/provincetown$/);
    await expect(getBreadcrumb(page)).toContainText(/Authorities\s*›\s*Provincetown Harbor/);
    await expect(shell).toHaveAttribute("data-console-position", "half");
  });

  test("[Tier 1] F8-T1-4 Admin mounts Console V2 while customer and visitor see zero Console grip and /console/* redirects safely", async ({
    page,
    consoleApp,
  }) => {
    await consoleApp.gotoTown("/console/moorings");
    await waitForChartReady(page);
    const { shell, grip, selectionActions } = getConsoleLocators(page);
    await expect(shell).toHaveAttribute("data-console-position", "half");
    await expect(grip).toBeVisible();

    consoleApp.setPersona("customer");
    await consoleApp.gotoTown("/");
    await waitForChartReady(page);
    expect(await grip.count()).toBe(0);
    expect(await shell.count()).toBe(0);
    expect(await selectionActions.count()).toBe(0);

    await consoleApp.gotoTown("/console/moorings");
    await expect(page).toHaveURL(/\/provincetown\/?$/);
    await consoleApp.gotoTown(`/console/moorings/${IDS.mooring114}`);
    await expect(page).toHaveURL(/\/provincetown\/?$/);
    await consoleApp.gotoApex("/console/authorities");
    await expect(page).toHaveURL(/\/$/);

    await consoleApp.gotoTown("/applications");
    await expect(page.locator('[data-resident-sheet="1"]')).toBeVisible();
    expect(await grip.count()).toBe(0);

    consoleApp.setPersona("visitor");
    await consoleApp.gotoTown("/");
    await waitForChartReady(page);
    expect(await grip.count()).toBe(0);
    await consoleApp.gotoTown("/console/moorings");
    await expect(page).toHaveURL(/\/login\?next=%2Fprovincetown%2Fconsole%2Fmoorings/);
  });

  test.describe("envBanner + impersonation bar offsets across all 5 positions", () => {
    test.use({ envBanner: true, persona: "impersonating" });

    test("[Tier 1] F8-T1-5 --env-banner-h and --impersonation-bar-h clear top pill and all 5 Console positions", async ({
      page,
      consoleApp,
    }) => {
      await consoleApp.gotoTown("/");
      await waitForChartReady(page);

      const bannerBox = await page.locator('body > div[role="note"]').boundingBox();
      const impBox = await page.getByRole("region", { name: "Impersonation status" }).boundingBox();
      expect(bannerBox).not.toBeNull();
      expect(impBox).not.toBeNull();
      const topOffset = bannerBox!.height + impBox!.height;

      const { shell, pill } = getConsoleLocators(page);
      await expect(pill).toBeVisible();
      const pillInit = await pill.boundingBox();
      expect(pillInit).not.toBeNull();
      expect(pillInit!.y).toBeGreaterThanOrEqual(topOffset + 8);

      await clickChartCoord(page, MOORING_COORDS[IDS.mooring114]);

      const panel = page.locator('[data-console-panel="true"]');
      for (const pos of ["Visor", "Half down", "Full down", "Left side"] as const) {
        await selectConsolePosition(page, pos);
        const pillBox = await pill.boundingBox();
        const panelBox = await panel.boundingBox();
        expect(pillBox).not.toBeNull();
        expect(panelBox).not.toBeNull();
        expect(pillBox!.y).toBeGreaterThanOrEqual(topOffset);
        expect(panelBox!.y).toBeGreaterThanOrEqual(topOffset);

        const returnBtn = page.getByRole("button", { name: "Return to my account" });
        const btnBox = await returnBtn.boundingBox();
        expect(btnBox).not.toBeNull();
        const hitOk = await page.evaluate(
          ({ x, y }) => {
            const el = document.elementFromPoint(x, y);
            return Boolean(el && /Return to my account/i.test(el.textContent ?? ""));
          },
          { x: btnBox!.x + btnBox!.width / 2, y: btnBox!.y + btnBox!.height / 2 },
        );
        expect(hitOk).toBe(true);
      }
    });
  });

  test.describe("phone 390x844 Esc modal layering", () => {
    test.use({ viewport: { width: 390, height: 844 }, hasTouch: true });

    test("[Tier 1] F8-T1-6 Esc modal layering: UniversalSearch -> phone admin drawer -> Console retract", async ({
      page,
      consoleApp,
    }) => {
      await consoleApp.gotoTown("/console/moorings");
      await waitForChartReady(page);
      const { shell } = getConsoleLocators(page);
      await expect(shell).toHaveAttribute("data-console-position", "half");

      const menuBtn = page.getByRole("button", { name: "Open admin menu" });
      await menuBtn.tap();
      await expect(page.locator("aside#admin-sidebar")).toBeVisible();

      await page.keyboard.press("ControlOrMeta+k");
      const searchDialog = page.getByRole("dialog", { name: "Universal search" });
      await expect(searchDialog).toBeVisible();

      await page.keyboard.press("Escape");
      await expect(searchDialog).toBeHidden();
      await expect(page.locator("aside#admin-sidebar")).toBeVisible();
      await expect(shell).toHaveAttribute("data-console-position", "half");

      await page.keyboard.press("Escape");
      await expect(page.locator("aside#admin-sidebar")).toBeHidden();
      await expect(shell).toHaveAttribute("data-console-position", "half");

      await page.keyboard.press("Escape");
      await expect(shell).toHaveAttribute("data-console-position", "retracted");
      await expect(getPrimaryChartCanvas(page)).toBeVisible();
    });
  });
});

test.describe("F8 Tier 2: Form Nesting, Print, Mobile Offsets, Redirects, Focus Return & Route Parity", () => {
  test("[Tier 2] F8-T2-1 Zero nested forms across active Console V2 forms over live chart", async ({
    page,
    consoleApp,
  }) => {
    const { shell } = getConsoleLocators(page);

    await consoleApp.gotoTown(`/console/moorings/${IDS.mooring114}`);
    await waitForChartReady(page);
    await expect(shell).toHaveAttribute("data-console-position", "half");
    await page.getByRole("button", { name: "Edit" }).first().click();
    await page.getByRole("button", { name: "Log inspection" }).click();
    await page.getByRole("button", { name: "Record position check" }).click();
    expect(await page.locator("form form").count()).toBe(0);

    await consoleApp.gotoTown(`/console/applications/${IDS.appPending}`);
    await waitForChartReady(page);
    await expect(shell).toHaveAttribute("data-console-position", "half");
    expect(await page.locator("form form").count()).toBe(0);

    await consoleApp.gotoTown(`/console/inventory-records/${IDS.invRoot}/${IDS.invUnit}`);
    await waitForChartReady(page);
    await expect(shell).toHaveAttribute("data-console-position", "half");
    expect(await page.locator("form form").count()).toBe(0);

    await consoleApp.gotoTown(`/console/patons/${IDS.paton1}`);
    await waitForChartReady(page);
    await expect(shell).toHaveAttribute("data-console-position", "half");
    await page.getByRole("button", { name: /Edit station details/i }).click();
    expect(await page.locator("form form").count()).toBe(0);

    await consoleApp.gotoTown("/console/users");
    await waitForChartReady(page);
    await expect(shell).toHaveAttribute("data-console-position", "half");
    const newPersonBtn = page.getByRole("button", { name: "New person" });
    if (await newPersonBtn.isVisible()) {
      await newPersonBtn.click();
    }
    await expect(page.getByRole("heading", { level: 2, name: "New person" })).toBeVisible();
    expect(await page.locator("form form").count()).toBe(0);
  });

  test.describe("CG-2554 print layout with envBanner and impersonating", () => {
    test.use({ envBanner: true, persona: "impersonating" });

    test("[Tier 2] F8-T2-2 CG-2554 PATON print layout hides Console pill, grip, sidebar, map canvas, and impersonation bar", async ({
      page,
      consoleApp,
    }) => {
      await consoleApp.gotoTown(`/console/patons/${IDS.paton1}/cg-2554`);
      await waitForChartReady(page);

      const { shell, pill, grip } = getConsoleLocators(page);
      await expect(shell).toBeVisible();
      await expect(pill).toBeVisible();
      await expect(grip).toBeVisible();
      await expect(page.getByText("U.S. Coast Guard Form CG-2554 Summary")).toBeVisible();
      await expect(page.getByRole("heading", { level: 2, name: "Breakwater Light A" })).toBeVisible();
      await expect(page.getByText("LLNR-101")).toBeVisible();

      try {
        await page.emulateMedia({ media: "print" });
        await expect(pill).toBeHidden();
        await expect(grip).toBeHidden();
        await expect(page.locator("aside#admin-sidebar")).toBeHidden();
        await expect(page.getByRole("button", { name: /Print CG-2554/i })).toBeHidden();
        await expect(page.getByRole("region", { name: "Impersonation status" })).toBeHidden();
        await expect(getPrimaryChartCanvas(page)).toBeHidden();
        await expect(page.getByText("U.S. Coast Guard Form CG-2554 Summary")).toBeVisible();
        await expect(page.getByText("Core CG-2554 Station Fields")).toBeVisible();
      } finally {
        await page.emulateMedia({ media: "screen" });
      }
    });
  });

  test.describe("phone 390x844 envBanner + impersonation bar offsets", () => {
    test.use({ envBanner: true, persona: "impersonating", viewport: { width: 390, height: 844 }, hasTouch: true });

    test("[Tier 2] F8-T2-3 envBanner + impersonation bar offsets at 390x844 mobile across all 5 positions", async ({
      page,
      consoleApp,
    }) => {
      await consoleApp.gotoTown("/");
      await waitForChartReady(page);

      const bannerBox = await page.locator('body > div[role="note"]').boundingBox();
      const impBox = await page.getByRole("region", { name: "Impersonation status" }).boundingBox();
      expect(bannerBox).not.toBeNull();
      expect(impBox).not.toBeNull();
      const topOffset = bannerBox!.height + impBox!.height;

      const { pill } = getConsoleLocators(page);
      await expect(pill).toBeVisible();
      const pillInit = await pill.boundingBox();
      expect(pillInit).not.toBeNull();
      expect(pillInit!.y).toBeGreaterThanOrEqual(topOffset);

      await clickChartCoord(page, MOORING_COORDS[IDS.mooring114]);
      for (const pos of ["Visor", "Half down", "Full down", "Left side"] as const) {
        await selectConsolePosition(page, pos);
        const pillBox = await pill.boundingBox();
        expect(pillBox).not.toBeNull();
        expect(pillBox!.y).toBeGreaterThanOrEqual(topOffset);
        await expect(page.getByRole("button", { name: "Return to my account" })).toBeVisible();
      }
    });
  });

  test("[Tier 2] F8-T2-4 Legacy /admin/* redirects enter Console V2 over live chart and town admin lacks apex routes", async ({
    page,
    consoleApp,
  }) => {
    const { shell } = getConsoleLocators(page);

    await consoleApp.gotoTown("/admin/moorings");
    await waitForChartReady(page);
    await expect(page).toHaveURL(/\/provincetown\/console\/moorings$/);
    await expect(shell).toHaveAttribute("data-console-position", "half");
    expect(await page.locator('[data-testid="tideline-chart-backdrop"]').count()).toBe(0);
    expect(await getMapCanvasBox(page)).toEqual({ x: 0, y: 0, width: 1440, height: 900 });

    await consoleApp.gotoTown(`/admin/moorings/${IDS.mooring114}`);
    await waitForChartReady(page);
    await expect(page).toHaveURL(new RegExp(`/provincetown/console/moorings/${IDS.mooring114}$`));
    await expect(shell).toHaveAttribute("data-console-position", "half");

    await consoleApp.gotoApex("/console/authorities");
    await expect(page).toHaveURL(/\/$/);
    await consoleApp.gotoApex("/console/tracker");
    await expect(page).toHaveURL(/\/$/);
  });

  test("[Tier 2] F8-T2-5 Dialog Esc focus return and NotificationBell popover Esc precede Console retraction", async ({
    page,
    consoleApp,
  }) => {
    await consoleApp.gotoTown("/console/moorings");
    await waitForChartReady(page);
    const { shell } = getConsoleLocators(page);
    await expect(shell).toHaveAttribute("data-console-position", "half");

    await page.getByRole("button", { name: "Notifications, 1 to do" }).click();
    const bellRegion = page.getByRole("region", { name: "Harbor action items" });
    await expect(bellRegion).toBeVisible();
    await page.keyboard.press("Escape");
    await expect(bellRegion).toBeHidden();
    await expect(shell).toHaveAttribute("data-console-position", "half");

    const searchBtn = page.getByRole("button", { name: "Universal search" });
    await searchBtn.click();
    const searchDialog = page.getByRole("dialog", { name: "Universal search" });
    await expect(searchDialog).toBeVisible();
    await searchDialog.getByRole("combobox").fill("Jane");
    await page.keyboard.press("Escape");
    await expect(searchDialog).toBeHidden();
    await expect(shell).toHaveAttribute("data-console-position", "half");
    await expect(searchBtn).toBeFocused();

    await page.keyboard.press("Escape");
    await expect(shell).toHaveAttribute("data-console-position", "retracted");
  });

  test("[Tier 2] F8-T2-6 Console routeTable parity across all Console V2 URLs and NotFound recovery over live chart", async ({
    page,
    consoleApp,
  }) => {
    const routes = [
      "/console/harbor",
      "/console",
      "/console/permits?tab=queue",
      "/console/moorings",
      "/console/waitlists",
      "/console/users",
      "/console/vessels",
      "/console/areas",
      "/console/patons",
      "/console/incidents",
      "/console/messages",
      "/console/desk",
      "/console/activity",
    ];

    const { shell } = getConsoleLocators(page);
    for (const r of routes) {
      await consoleApp.gotoTown(r);
      await waitForChartReady(page);
      await expect(shell, `Console shell missing on ${r}`).toBeVisible();
      await expect(getPrimaryChartCanvas(page), `Live canvas missing on ${r}`).toBeVisible();
      expect(await page.locator('[data-testid="map-frame-park"] .maplibregl-canvas').count()).toBe(0);
    }

    await consoleApp.gotoTown("/console/nonexistent-route");
    await waitForChartReady(page);
    await expect(shell).toBeVisible();
    await expect(getPrimaryChartCanvas(page)).toBeVisible();
  });
});
