import { expect, test } from "./fixtures";
import {
  clickChartCoord,
  getBreadcrumb,
  getConsoleLocators,
  getMooringScreenPoint,
  getPositionControl,
  openPositionChooser,
  selectConsolePosition,
  waitForChartReady,
} from "./helpers";
import { IDS, MOORING_COORDS } from "./mockData";

test.describe("F5 Tier 1: Top-Left Breadcrumbs & Index/Detail Position Rules", () => {
  test("[Tier 1] F5-T1-1 Moorings › M-114 default breadcrumb and index navigation", async ({
    page,
    consoleApp,
  }) => {
    await consoleApp.gotoTown(`/console/moorings/${IDS.mooring114}`);
    await waitForChartReady(page);

    const { shell } = getConsoleLocators(page);
    const heading = page.getByRole("heading", { name: "M-114" }).first();
    await expect(heading).toBeVisible();

    const breadcrumb = getBreadcrumb(page);
    await expect(breadcrumb).toBeVisible();
    const text = (await breadcrumb.innerText()).trim();
    expect(text).toMatch(/Moorings\s*›\s*M-114/);
    expect(text).not.toContain("←");
    expect(text).not.toContain("Harbor settings");

    const bcBox = await breadcrumb.boundingBox();
    const hBox = await heading.boundingBox();
    const shellBox = await shell.boundingBox();
    expect(bcBox).not.toBeNull();
    expect(hBox).not.toBeNull();
    expect(shellBox).not.toBeNull();
    expect(bcBox!.y).toBeLessThanOrEqual(hBox!.y + 4);
    expect(bcBox!.x).toBeLessThan(shellBox!.x + shellBox!.width * 0.65);

    const parentLink = breadcrumb.getByRole("link", { name: "Moorings", exact: true });
    await expect(parentLink).toBeVisible();
    await expect(parentLink).toHaveAttribute("href", /\/provincetown\/console\/moorings$/);

    await parentLink.click();
    await expect(page).toHaveURL(/\/provincetown\/console\/moorings$/);
    await expect(page.getByRole("heading", { level: 1, name: "Moorings" })).toBeVisible();
    await expect(page.getByRole("link", { name: "M-114" }).first()).toBeVisible();
  });

  test("[Tier 1] F5-T1-2 Every town detail record type renders <Index> › <Record> mapping to its canonical index", async ({
    page,
    consoleApp,
  }) => {
    test.setTimeout(120_000);
    const cases: Array<{
      detailPath: string;
      parentLabel: RegExp;
      parentHref: RegExp;
      recordText: RegExp;
      expectedUrl: RegExp;
    }> = [
      {
        detailPath: `/console/moorings/${IDS.mooring114}`,
        parentLabel: /^Moorings$/i,
        parentHref: /\/provincetown\/console\/moorings$/,
        recordText: /M-114/i,
        expectedUrl: /\/provincetown\/console\/moorings$/,
      },
      {
        detailPath: `/console/permits/${IDS.permit115}`,
        parentLabel: /^Permits & applications$/i,
        parentHref: /\/provincetown\/console\/permits\?tab=queue$/,
        recordText: /M-2026-015/i,
        expectedUrl: /\/provincetown\/console\/permits\?tab=queue$/,
      },
      {
        detailPath: `/console/applications/${IDS.appPending}`,
        parentLabel: /^Permits & applications$/i,
        parentHref: /\/provincetown\/console\/permits\?tab=queue$/,
        recordText: /2026-0041/,
        expectedUrl: /\/provincetown\/console\/permits\?tab=queue$/,
      },
      {
        detailPath: `/console/waitlists/${IDS.appWaitlist}`,
        parentLabel: /^Waitlists$/i,
        parentHref: /\/provincetown\/console\/waitlists$/,
        recordText: /2026-0042/,
        expectedUrl: /\/provincetown\/console\/waitlists$/,
      },
      {
        detailPath: `/console/users/${IDS.userJane}`,
        parentLabel: /^People$/i,
        parentHref: /\/provincetown\/console\/users$/,
        recordText: /Jane Doe/i,
        expectedUrl: /\/provincetown\/console\/users$/,
      },
      {
        detailPath: `/console/vessels/${IDS.vesselSeaBreeze}`,
        parentLabel: /^(Vessels|All vessels)$/i,
        parentHref: /\/provincetown\/console\/vessels$/,
        recordText: /Sea Breeze/i,
        expectedUrl: /\/provincetown\/console\/vessels$/,
      },
      {
        detailPath: `/console/areas/mooring_field/${IDS.mooringField1}`,
        parentLabel: /^Fields & areas$/i,
        parentHref: /\/provincetown\/console\/areas$/,
        recordText: /MacMillan Inner Field/i,
        expectedUrl: /\/provincetown\/console\/areas$/,
      },
      {
        detailPath: `/console/inventory-records/${IDS.invRoot}/${IDS.invUnit}`,
        parentLabel: /^Kayak racks$/i,
        parentHref: new RegExp(`/provincetown/console/inventory-records/${IDS.invRoot}$`),
        recordText: /Rack A · Slot 1|Slot 1/i,
        expectedUrl: new RegExp(`/provincetown/console/inventory-records/${IDS.invRoot}$`),
      },
      {
        detailPath: `/console/patons/${IDS.paton1}`,
        parentLabel: /^(PATONs|All PATONs)$/i,
        parentHref: /\/provincetown\/console\/patons$/,
        recordText: /Breakwater Light A/i,
        expectedUrl: /\/provincetown\/console\/patons$/,
      },
      {
        detailPath: `/console/incidents/${IDS.incident1}`,
        parentLabel: /^Incidents$/i,
        parentHref: /\/provincetown\/console\/incidents$/,
        recordText: /INC-2026-001|Channel marker drift/i,
        expectedUrl: /\/provincetown\/console\/incidents$/,
      },
      {
        detailPath: `/console/messages/${IDS.broadcast1}`,
        parentLabel: /^Messages$/i,
        parentHref: /\/provincetown\/console\/messages$/,
        recordText: /Spring harbor opening/i,
        expectedUrl: /\/provincetown\/console\/messages$/,
      },
      {
        detailPath: `/console/invoices/${IDS.invoice1}`,
        parentLabel: /^Payments$/i,
        parentHref: /\/provincetown\/console\/permits\?tab=payments$/,
        recordText: /2026-0099/,
        expectedUrl: /\/provincetown\/console\/permits\?tab=payments$/,
      },
    ];

    const { shell } = getConsoleLocators(page);
    for (const c of cases) {
      await consoleApp.gotoTown(c.detailPath);
      await waitForChartReady(page);

      const breadcrumb = shell.locator('nav[aria-label="Breadcrumb"]').first();
      await expect(breadcrumb, `Breadcrumb missing on ${c.detailPath}`).toBeVisible();
      const fullText = (await breadcrumb.innerText()).trim();
      expect(fullText, `Expected › separator on ${c.detailPath}`).toContain("›");
      expect(fullText, `Expected record text on ${c.detailPath}`).toMatch(c.recordText);

      const parentLink = breadcrumb.getByRole("link", { name: c.parentLabel }).first();
      await expect(parentLink, `Parent link missing on ${c.detailPath}`).toBeVisible();
      await expect(parentLink).toHaveAttribute("href", c.parentHref);

      await parentLink.click();
      await expect(page).toHaveURL(c.expectedUrl);
      await expect(shell).toHaveAttribute("data-console-position", "half");
    }
  });

  test("[Tier 1] F5-T1-3 Clicking parent breadcrumb from Visor transitions to Half down", async ({
    page,
    consoleApp,
  }) => {
    await consoleApp.gotoTown("/");
    await waitForChartReady(page);
    await clickChartCoord(page, MOORING_COORDS[IDS.mooring114]);

    const { shell } = getConsoleLocators(page);
    await expect(shell).toHaveAttribute("data-console-position", "visor");

    const breadcrumb = getBreadcrumb(page);
    await expect(breadcrumb).toBeVisible();
    await expect(breadcrumb).toContainText(/Moorings\s*›\s*M-114/);

    await breadcrumb.getByRole("link", { name: "Moorings" }).click();
    await expect(page).toHaveURL(/\/provincetown\/console\/moorings$/);
    await expect(shell).toHaveAttribute("data-console-position", "half");
    await expect(page.locator("aside#admin-sidebar")).toBeVisible();
    await expect(page.getByRole("heading", { level: 1, name: "Moorings" })).toBeVisible();
  });

  test("[Tier 1] F5-T1-4 Clicking parent breadcrumb from Left side transitions to Half down", async ({
    page,
    consoleApp,
  }) => {
    await consoleApp.gotoTown("/");
    await waitForChartReady(page);
    await clickChartCoord(page, MOORING_COORDS[IDS.mooring114]);
    await selectConsolePosition(page, "Left side");

    const { shell } = getConsoleLocators(page);
    await expect(shell).toHaveAttribute("data-console-position", "left");

    const breadcrumb = getBreadcrumb(page);
    await expect(breadcrumb).toBeVisible();
    await expect(breadcrumb).toContainText(/Moorings\s*›\s*M-114/);

    await breadcrumb.getByRole("link", { name: "Moorings" }).click();
    await expect(page).toHaveURL(/\/provincetown\/console\/moorings$/);
    await expect(shell).toHaveAttribute("data-console-position", "half");
  });

  test("[Tier 1] F5-T1-5 Clicking parent breadcrumb from Half down and Full down stays in place", async ({
    page,
    consoleApp,
  }) => {
    await consoleApp.gotoTown(`/console/moorings/${IDS.mooring114}`);
    await waitForChartReady(page);

    const { shell } = getConsoleLocators(page);
    await selectConsolePosition(page, "Half down");
    await getBreadcrumb(page).getByRole("link", { name: "Moorings" }).click();
    await expect(page).toHaveURL(/\/provincetown\/console\/moorings$/);
    await expect(shell).toHaveAttribute("data-console-position", "half");

    await page.getByRole("link", { name: "M-115" }).first().click();
    await expect(page).toHaveURL(new RegExp(`/provincetown/console/moorings/${IDS.mooring115}(?:$|\\?)`));
    await selectConsolePosition(page, "Full down");
    await getBreadcrumb(page).getByRole("link", { name: "Moorings" }).click();
    await expect(page).toHaveURL(/\/provincetown\/console\/moorings$/);
    await expect(shell).toHaveAttribute("data-console-position", "full");
  });

  test("[Tier 1] F5-T1-6 Unselected index opens in Half down with Visor and Left side disabled until selecting a record", async ({
    page,
    consoleApp,
  }) => {
    await consoleApp.gotoTown("/console/moorings");
    await waitForChartReady(page);

    const { shell } = getConsoleLocators(page);
    await expect(shell).toHaveAttribute("data-console-position", "half");
    await openPositionChooser(page);
    await expect(getPositionControl(page, "Visor")).toBeDisabled();
    await expect(getPositionControl(page, "Left side")).toBeDisabled();

    await page.getByRole("link", { name: "M-114" }).first().click();
    await expect(page).toHaveURL(new RegExp(`/provincetown/console/moorings/${IDS.mooring114}(?:$|\\?)`));

    await openPositionChooser(page);
    await expect(getPositionControl(page, "Visor")).toBeEnabled();
    await expect(getPositionControl(page, "Left side")).toBeEnabled();

    await selectConsolePosition(page, "Visor");
    await expect(shell).toHaveAttribute("data-console-position", "visor");
    await expect(shell).toContainText("M-114");
  });
});

test.describe("F5 Tier 2: Apex, Mobile, History, Sanitization, 404 & Transition Corner Cases", () => {
  test("[Tier 2] F5-T2-1 Apex Superuser breadcrumbs Authorities › Provincetown Harbor and Tracker › #834 Console V2", async ({
    page,
    consoleApp,
  }) => {
    consoleApp.setPersona("super");
    const { shell } = getConsoleLocators(page);

    await consoleApp.gotoApex("/console/authorities/provincetown");
    await waitForChartReady(page);
    await selectConsolePosition(page, "Left side");
    const authBc = getBreadcrumb(page);
    await expect(authBc).toBeVisible();
    await expect(authBc).toContainText(/Authorities\s*›\s*Provincetown Harbor/);
    await authBc.getByRole("link", { name: "Authorities" }).click();
    await expect(page).toHaveURL(/\/console\/authorities$/);
    await expect(shell).toHaveAttribute("data-console-position", "half");

    await consoleApp.gotoApex("/console/tracker/834");
    await waitForChartReady(page);
    await selectConsolePosition(page, "Visor");
    const trackerBc = getBreadcrumb(page);
    await expect(trackerBc).toBeVisible();
    await expect(trackerBc).toContainText(/Tracker\s*›.*Console V2/);
    await trackerBc.getByRole("link", { name: "Tracker" }).click();
    await expect(page).toHaveURL(/\/console\/tracker$/);
    await expect(shell).toHaveAttribute("data-console-position", "half");
  });

  test.describe("phone 390x844 breadcrumb visibility", () => {
    test.use({ viewport: { width: 390, height: 844 }, hasTouch: true });

    test("[Tier 2] F5-T2-2 Phone 390x844 breadcrumb visibility on PersonPage, person thread, and CG-2554", async ({
      page,
      consoleApp,
    }) => {
      await consoleApp.gotoTown(`/console/users/${IDS.userJane}`);
      await waitForChartReady(page);
      const personBc = getBreadcrumb(page);
      await expect(personBc).toBeVisible();
      await expect(personBc).toContainText(/People\s*›\s*Jane Doe/);

      await consoleApp.gotoTown(`/console/messages/people/${IDS.userSam}`);
      await waitForChartReady(page);
      const msgBc = getBreadcrumb(page);
      await expect(msgBc).toBeVisible();
      await expect(msgBc).toContainText(/Messages\s*›\s*Sam Skipper/);

      await consoleApp.gotoTown(`/console/patons/${IDS.paton1}/cg-2554`);
      await waitForChartReady(page);
      const cgBc = getBreadcrumb(page);
      await expect(cgBc).toBeVisible();
      await expect(cgBc).toContainText("›");
      await expect(cgBc.getByRole("link").first()).toHaveAttribute(
        "href",
        new RegExp(`/provincetown/console/patons/${IDS.paton1}$`),
      );
    });
  });

  test("[Tier 2] F5-T2-3 Browser Back/Forward and deep-link URL query preservation", async ({
    page,
    consoleApp,
  }) => {
    await consoleApp.gotoTown("/console/moorings?view=assigned");
    await waitForChartReady(page);

    const { shell } = getConsoleLocators(page);
    await page.getByRole("link", { name: "M-115" }).first().click();
    await expect(page).toHaveURL(new RegExp(`/provincetown/console/moorings/${IDS.mooring115}`));

    const bc = getBreadcrumb(page);
    await expect(bc).toContainText(/Moorings\s*›\s*M-115/);
    const parentLink = bc.getByRole("link", { name: "Moorings" });
    await expect(parentLink).toHaveAttribute("href", /\/provincetown\/console\/moorings\?view=assigned$/);

    await parentLink.click();
    await expect(page).toHaveURL(/\/provincetown\/console\/moorings\?view=assigned$/);
    await expect(shell).toHaveAttribute("data-console-position", "half");

    await page.goBack({ waitUntil: "commit" });
    await expect(page).toHaveURL(new RegExp(`/provincetown/console/moorings/${IDS.mooring115}`));
    await expect(shell).toContainText("M-115");

    await page.goForward({ waitUntil: "commit" });
    await expect(page).toHaveURL(/\/provincetown\/console\/moorings\?view=assigned$/);
    await expect(shell).toHaveAttribute("data-console-position", "half");

    await consoleApp.gotoTown(`/console/permits/${IDS.permit115}`);
    await waitForChartReady(page);
    await expect(getBreadcrumb(page)).toContainText(/Permits & applications\s*›.*M-2026-015/);
  });

  test("[Tier 2] F5-T2-4 Unsafe returnTo query parameter sanitization across detail routes", async ({
    page,
    consoleApp,
  }) => {
    const cases = [
      {
        path: `/console/moorings/${IDS.mooring114}?returnTo=${encodeURIComponent("https://evil.example/phish")}`,
        expected: /\/provincetown\/console\/moorings$/,
      },
      {
        path: `/console/permits/${IDS.permit115}?returnTo=${encodeURIComponent("//evil.example/steal")}`,
        expected: /\/provincetown\/console\/permits\?tab=queue$/,
      },
      {
        path: `/console/areas/mooring_field/${IDS.mooringField1}?returnTo=${encodeURIComponent("/\\evil.example")}`,
        expected: /\/provincetown\/console\/areas$/,
      },
      {
        path: `/console/inventory-records/${IDS.invRoot}/${IDS.invUnit}?returnTo=${encodeURIComponent("javascript:alert(1)")}`,
        expected: new RegExp(`/provincetown/console/inventory-records/${IDS.invRoot}$`),
      },
    ];

    let expectedOrigin: string | null = null;
    for (const c of cases) {
      await consoleApp.gotoTown(c.path);
      await waitForChartReady(page);
      expectedOrigin ??= new URL(page.url()).origin;
      const bc = getBreadcrumb(page);
      await expect(bc).toBeVisible();
      await expect(bc).toContainText("›");
      const link = bc.getByRole("link").first();
      await expect(link).toHaveAttribute("href", c.expected);
      await link.click();
      await expect(page).toHaveURL(c.expected);
      expect(new URL(page.url()).origin).toBe(expectedOrigin);
    }
  });

  test("[Tier 2] F5-T2-5 Missing / 404 detail record still renders valid parent breadcrumb back to index", async ({
    page,
    consoleApp,
  }) => {
    consoleApp.allowExpectedHttpError(404, "/admin/moorings/");
    consoleApp.allowExpectedHttpError(404, "/admin/users/");
    consoleApp.allowExpectedHttpError(404, "/admin/authorities/");
    consoleApp.allowExpectedHttpError(404, "/admin/tenants/");
    consoleApp.allowExpectedHttpError(404, "/admin/tracker/items/");

    const { shell } = getConsoleLocators(page);

    await consoleApp.gotoTown("/console/moorings/00000000-0000-4000-8000-000000009999");
    await waitForChartReady(page);
    const mooringBc = getBreadcrumb(page);
    await expect(mooringBc).toBeVisible();
    await expect(mooringBc).toContainText("›");
    await mooringBc.getByRole("link", { name: "Moorings" }).click();
    await expect(page).toHaveURL(/\/provincetown\/console\/moorings$/);
    await expect(shell).toHaveAttribute("data-console-position", "half");

    await consoleApp.gotoTown("/console/users/00000000-0000-4000-8000-000000009999");
    await waitForChartReady(page);
    const userBc = getBreadcrumb(page);
    await expect(userBc).toBeVisible();
    await expect(userBc).toContainText("›");
    await userBc.getByRole("link", { name: "People" }).click();
    await expect(page).toHaveURL(/\/provincetown\/console\/users$/);

    consoleApp.setPersona("super");
    await consoleApp.gotoApex("/console/authorities/nonexistent-town");
    await waitForChartReady(page);
    const authBc = getBreadcrumb(page);
    await expect(authBc).toBeVisible();
    await expect(authBc).toContainText("›");
    await authBc.getByRole("link", { name: "Authorities" }).click();
    await expect(page).toHaveURL(/\/console\/authorities$/);

    await consoleApp.gotoApex("/console/tracker/999999");
    await waitForChartReady(page);
    const trackerBc = getBreadcrumb(page);
    await expect(trackerBc).toBeVisible();
    await expect(trackerBc).toContainText("›");
    await trackerBc.getByRole("link", { name: "Tracker" }).click();
    await expect(page).toHaveURL(/\/console\/tracker$/);
  });

  test("[Tier 2] F5-T2-6 Switching from Visor/Full down across indexes enforces position capability rules", async ({
    page,
    consoleApp,
  }) => {
    await consoleApp.gotoTown("/");
    await waitForChartReady(page);

    const pt114 = await getMooringScreenPoint(page, MOORING_COORDS[IDS.mooring114]);
    await page.mouse.click(Math.round(pt114.x), Math.round(pt114.y));
    const { shell } = getConsoleLocators(page);
    await expect(shell).toHaveAttribute("data-console-position", "visor");

    await getBreadcrumb(page).getByRole("link", { name: "Moorings" }).click();
    await expect(shell).toHaveAttribute("data-console-position", "half");

    const sidebar = page.locator("aside#admin-sidebar");
    await sidebar.getByRole("link", { name: "Vessels", exact: true }).click();
    await expect(page).toHaveURL(/\/provincetown\/console\/vessels$/);
    await expect(shell).toHaveAttribute("data-console-position", "half");
    await openPositionChooser(page);
    await expect(getPositionControl(page, "Visor")).toBeDisabled();
    await expect(getPositionControl(page, "Left side")).toBeDisabled();

    await page.getByRole("link", { name: "Sea Breeze" }).first().click();
    await expect(page).toHaveURL(new RegExp(`/provincetown/console/vessels/${IDS.vesselSeaBreeze}(?:$|\\?)`));
    await selectConsolePosition(page, "Full down");

    await sidebar.getByRole("link", { name: "Moorings", exact: true }).click();
    await expect(page).toHaveURL(/\/provincetown\/console\/moorings$/);
    await expect(shell).toHaveAttribute("data-console-position", "full");
    await openPositionChooser(page);
    await expect(getPositionControl(page, "Visor")).toBeDisabled();
    await expect(getPositionControl(page, "Left side")).toBeDisabled();
  });
});
