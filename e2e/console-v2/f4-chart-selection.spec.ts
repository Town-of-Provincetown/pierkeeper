import { expect, test } from "./fixtures";
import {
  captureCanvasPatch,
  clickChartCoord,
  countPatchDiffPixels,
  getBreadcrumb,
  getConsoleLocators,
  getMapCanvasBox,
  getMooringScreenPoint,
  getPositionControl,
  getPrimaryChartControl,
  getPrimaryChartZoomIn,
  measureMooringCentroid,
  openPositionChooser,
  readPointerCoordsAt,
  selectConsolePosition,
  touchDragPoints,
  transformPointAfterPanAndZoom,
  waitForChartReady,
} from "./helpers";
import { IDS, MOORING_COORDS, WATER_COORDS } from "./mockData";

test.describe("F4 Tier 1: Chart Mooring Selection & Empty-Water Rules", () => {
  test("[Tier 1] F4-T1-01 Mooring click (M-114) from Retracted opens Visor, highlights M-114, and suppresses legacy popup", async ({
    page,
    consoleApp,
  }) => {
    await consoleApp.gotoTown("/");
    await waitForChartReady(page);

    const pt114 = await getMooringScreenPoint(page, MOORING_COORDS[IDS.mooring114]);
    const beforePatch = await captureCanvasPatch(page, pt114.x, pt114.y, 22);

    await page.mouse.click(Math.round(pt114.x), Math.round(pt114.y));

    const { shell } = getConsoleLocators(page);
    await expect(shell).toHaveAttribute("data-console-position", "visor");
    await expect(page).toHaveURL(new RegExp(`/provincetown/console/moorings/${IDS.mooring114}$`));
    await expect(shell).toContainText("M-114");
    await expect(getBreadcrumb(page)).toContainText(/Moorings\s*›\s*M-114/);
    expect(await getPrimaryChartControl(page, "maplibregl-popup").count()).toBe(0);

    const afterPatch = await captureCanvasPatch(page, pt114.x, pt114.y, 22);
    expect(countPatchDiffPixels(beforePatch, afterPatch)).toBeGreaterThanOrEqual(15);
  });

  test("[Tier 1] F4-T1-02 Select M-114 -> switch to M-115 in Visor -> tap empty water retracts and clears selection/highlight/actions (AC #2)", async ({
    page,
    consoleApp,
  }) => {
    await consoleApp.gotoTown("/");
    await waitForChartReady(page);

    const pt114 = await getMooringScreenPoint(page, MOORING_COORDS[IDS.mooring114]);
    const pt115 = await getMooringScreenPoint(page, MOORING_COORDS[IDS.mooring115]);
    const before114 = await captureCanvasPatch(page, pt114.x, pt114.y, 22);
    const before115 = await captureCanvasPatch(page, pt115.x, pt115.y, 22);

    const { shell, selectionActions } = getConsoleLocators(page);

    await page.mouse.click(Math.round(pt114.x), Math.round(pt114.y));
    await expect(shell).toHaveAttribute("data-console-position", "visor");
    await expect(shell).toContainText("M-114");
    const highlight114 = await captureCanvasPatch(page, pt114.x, pt114.y, 22);
    expect(countPatchDiffPixels(before114, highlight114)).toBeGreaterThanOrEqual(15);

    await page.mouse.click(Math.round(pt115.x), Math.round(pt115.y));
    await expect(shell).toHaveAttribute("data-console-position", "visor");
    await expect(shell).toContainText("M-115");
    await expect(shell).toContainText(/Assigned/i);

    const cleared114 = await captureCanvasPatch(page, pt114.x, pt114.y, 22);
    const highlight115 = await captureCanvasPatch(page, pt115.x, pt115.y, 22);
    expect(countPatchDiffPixels(before114, cleared114)).toBeLessThanOrEqual(2);
    expect(countPatchDiffPixels(before115, highlight115)).toBeGreaterThanOrEqual(15);

    await clickChartCoord(page, WATER_COORDS.openLowerRight);
    await expect(shell).toHaveAttribute("data-console-position", "retracted");

    const cleared115 = await captureCanvasPatch(page, pt115.x, pt115.y, 22);
    expect(countPatchDiffPixels(before115, cleared115)).toBeLessThanOrEqual(2);
    if ((await selectionActions.count()) > 0) {
      await expect(selectionActions).toBeHidden();
    } else {
      expect(await selectionActions.count()).toBe(0);
    }

    await openPositionChooser(page);
    await expect(getPositionControl(page, "Visor")).toBeDisabled();
    await expect(getPositionControl(page, "Left side")).toBeDisabled();
  });

  test("[Tier 1] F4-T1-03 Selecting another mooring while Console is open (Half down / Left side) swaps only the record and keeps position", async ({
    page,
    consoleApp,
  }) => {
    await consoleApp.gotoTown("/");
    await waitForChartReady(page);
    const { shell } = getConsoleLocators(page);

    const pt114 = await getMooringScreenPoint(page, MOORING_COORDS[IDS.mooring114]);
    const pt115 = await getMooringScreenPoint(page, MOORING_COORDS[IDS.mooring115]);
    const base114 = await captureCanvasPatch(page, pt114.x, pt114.y, 22);
    const base115 = await captureCanvasPatch(page, pt115.x, pt115.y, 22);

    await page.mouse.click(Math.round(pt114.x), Math.round(pt114.y));
    await selectConsolePosition(page, "Half down");

    await page.mouse.click(Math.round(pt115.x), Math.round(pt115.y));
    await expect(shell).toHaveAttribute("data-console-position", "half");
    await expect(page).toHaveURL(new RegExp(`/provincetown/console/moorings/${IDS.mooring115}$`));
    await expect(shell).toContainText("M-115");
    expect(countPatchDiffPixels(base115, await captureCanvasPatch(page, pt115.x, pt115.y, 22))).toBeGreaterThanOrEqual(15);

    await selectConsolePosition(page, "Left side");
    await page.mouse.click(Math.round(pt114.x), Math.round(pt114.y));
    await expect(shell).toHaveAttribute("data-console-position", "left");
    await expect(page).toHaveURL(new RegExp(`/provincetown/console/moorings/${IDS.mooring114}$`));
    await expect(shell).toContainText("M-114");
    expect(countPatchDiffPixels(base114, await captureCanvasPatch(page, pt114.x, pt114.y, 22))).toBeGreaterThanOrEqual(15);
  });

  test("[Tier 1] F4-T1-04 Empty water tap in Half down and Left side keeps M-115 open and preserves position (AC #3)", async ({
    page,
    consoleApp,
  }) => {
    await consoleApp.gotoTown("/");
    await waitForChartReady(page);
    const { shell, selectionActions } = getConsoleLocators(page);

    const pt115 = await getMooringScreenPoint(page, MOORING_COORDS[IDS.mooring115]);
    const base115 = await captureCanvasPatch(page, pt115.x, pt115.y, 22);

    await clickChartCoord(page, MOORING_COORDS[IDS.mooring114]);
    await page.mouse.click(Math.round(pt115.x), Math.round(pt115.y));
    await selectConsolePosition(page, "Half down");

    await clickChartCoord(page, WATER_COORDS.openLowerRight);
    await expect(shell).toHaveAttribute("data-console-position", "half");
    await expect(shell).toContainText("M-115");
    expect(countPatchDiffPixels(base115, await captureCanvasPatch(page, pt115.x, pt115.y, 22))).toBeGreaterThanOrEqual(15);

    await selectConsolePosition(page, "Left side");
    await clickChartCoord(page, WATER_COORDS.openLowerRight);
    await expect(shell).toHaveAttribute("data-console-position", "left");
    await expect(shell).toContainText("M-115");
    expect(countPatchDiffPixels(base115, await captureCanvasPatch(page, pt115.x, pt115.y, 22))).toBeGreaterThanOrEqual(15);

    await selectConsolePosition(page, "Retracted");
    await expect(selectionActions).toBeVisible();
    await expect(selectionActions).toContainText("M-115");
  });

  test.describe("phone 390x844 Left side right-strip selection", () => {
    test.use({ viewport: { width: 390, height: 844 }, hasTouch: true });

    test("[Tier 1] F4-T1-05 Phone 390x844 Left side right-strip taps M-115 and openLowerRight cleanly", async ({
      page,
      consoleApp,
    }) => {
      await consoleApp.gotoTown("/");
      await waitForChartReady(page);
      const { shell, selectionActions } = getConsoleLocators(page);

      const pt114 = await getMooringScreenPoint(page, MOORING_COORDS[IDS.mooring114]);
      const pt115 = await getMooringScreenPoint(page, MOORING_COORDS[IDS.mooring115]);
      const water = await getMooringScreenPoint(page, WATER_COORDS.openLowerRight);

      await page.touchscreen.tap(pt114.x, pt114.y);
      await expect(shell).toHaveAttribute("data-console-position", "visor");
      await expect(shell).toContainText("M-114");

      await selectConsolePosition(page, "Left side");
      await page.touchscreen.tap(pt115.x, pt115.y);
      await expect(shell).toHaveAttribute("data-console-position", "left");
      await expect(shell).toContainText("M-115");

      await page.touchscreen.tap(water.x, water.y);
      await expect(shell).toHaveAttribute("data-console-position", "left");
      await expect(shell).toContainText("M-115");

      await selectConsolePosition(page, "Visor");
      await page.touchscreen.tap(water.x, water.y);
      await expect(shell).toHaveAttribute("data-console-position", "retracted");
      if ((await selectionActions.count()) > 0) {
        await expect(selectionActions).toBeHidden();
      }
    });
  });
});

test.describe("F4 Tier 2: Drag-vs-Tap, Index Swap, Role Isolation & Restricted Water", () => {
  test("[Tier 2] F4-T2-01 (desktop 1440x900 mouse) Drag-vs-tap invariance starting over empty water", async ({
    page,
    consoleApp,
  }) => {
    await consoleApp.gotoTown("/");
    await waitForChartReady(page);
    const { shell } = getConsoleLocators(page);

    const pt114 = await getMooringScreenPoint(page, MOORING_COORDS[IDS.mooring114]);
    const water = await getMooringScreenPoint(page, WATER_COORDS.openLowerRight);
    await page.mouse.click(Math.round(pt114.x), Math.round(pt114.y));
    await expect(shell).toHaveAttribute("data-console-position", "visor");

    const beforeWater = await readPointerCoordsAt(page, water.x, water.y);
    await page.mouse.move(water.x, water.y);
    await page.mouse.down();
    await page.mouse.move(water.x - 85, water.y - 45, { steps: 10 });
    await page.waitForTimeout(60);
    await page.mouse.up();
    await page.waitForTimeout(150);

    const afterWater = await readPointerCoordsAt(page, water.x, water.y);
    expect(afterWater.dd).not.toBe(beforeWater.dd);
    await expect(shell).toHaveAttribute("data-console-position", "visor");
    await expect(shell).toContainText("M-114");
  });

  test.describe("phone 390x844 touch drag-vs-tap invariance", () => {
    test.use({ viewport: { width: 390, height: 844 }, hasTouch: true });

    test("[Tier 2] F4-T2-01 (phone 390x844 touch) Drag-vs-tap invariance starting over empty water", async ({
      page,
      consoleApp,
    }) => {
      await consoleApp.gotoTown("/");
      await waitForChartReady(page);
      const { shell } = getConsoleLocators(page);

      const pt114Phone = await getMooringScreenPoint(page, MOORING_COORDS[IDS.mooring114]);
      const waterPhone = await getMooringScreenPoint(page, WATER_COORDS.openLowerRight);
      await page.touchscreen.tap(pt114Phone.x, pt114Phone.y);
      await expect(shell).toHaveAttribute("data-console-position", "visor");

      const before114 = await measureMooringCentroid(page, {
        centerX: pt114Phone.x,
        centerY: pt114Phone.y,
        kind: "available",
      });
      await touchDragPoints(page, waterPhone, { x: waterPhone.x - 80, y: waterPhone.y - 40 }, { steps: 10 });
      await page.waitForTimeout(200);

      await expect(shell).toHaveAttribute("data-console-position", "visor");
      await expect(shell).toContainText("M-114");
      const moved114 = await measureMooringCentroid(page, {
        centerX: pt114Phone.x - 80,
        centerY: pt114Phone.y - 40,
        radiusPx: 30,
        kind: "available",
      });
      expect(moved114.pixelCount).toBeGreaterThanOrEqual(8);
      expect(Math.hypot(moved114.x - before114.x, moved114.y - before114.y)).toBeGreaterThan(30);
    });
  });

  test("[Tier 2] F4-T2-02 Drag-vs-tap invariance starting directly ON mooring marker M-115", async ({
    page,
    consoleApp,
  }) => {
    await consoleApp.gotoTown("/");
    await waitForChartReady(page);
    const { shell } = getConsoleLocators(page);

    const pt115 = await getMooringScreenPoint(page, MOORING_COORDS[IDS.mooring115]);
    const pt114 = await getMooringScreenPoint(page, MOORING_COORDS[IDS.mooring114]);

    await page.mouse.move(pt115.x, pt115.y);
    await page.mouse.down();
    await page.mouse.move(pt115.x + 60, pt115.y + 35, { steps: 10 });
    await page.waitForTimeout(60);
    await page.mouse.up();
    await page.waitForTimeout(150);

    await expect(shell).toHaveAttribute("data-console-position", "retracted");
    const moved115 = await measureMooringCentroid(page, {
      centerX: pt115.x + 60,
      centerY: pt115.y + 35,
      radiusPx: 26,
      kind: "assigned",
    });
    expect(moved115.pixelCount).toBeGreaterThanOrEqual(10);

    const moved114 = await measureMooringCentroid(page, {
      centerX: pt114.x + 60,
      centerY: pt114.y + 35,
      radiusPx: 26,
      kind: "available",
    });
    await page.mouse.click(Math.round(moved114.x), Math.round(moved114.y));
    await expect(shell).toHaveAttribute("data-console-position", "visor");
    await expect(shell).toContainText("M-114");

    await page.mouse.move(moved115.x, moved115.y);
    await page.mouse.down();
    await page.mouse.move(moved115.x - 40, moved115.y - 25, { steps: 10 });
    await page.waitForTimeout(60);
    await page.mouse.up();

    await expect(shell).toHaveAttribute("data-console-position", "visor");
    await expect(shell).toContainText("M-114");
  });

  test("[Tier 2] F4-T2-03 Selecting a mooring while Half down shows an unrelated admin index (/console/users) opens detail in Half down", async ({
    page,
    consoleApp,
  }) => {
    await consoleApp.gotoTown("/console/users");
    await waitForChartReady(page);
    const { shell } = getConsoleLocators(page);
    await expect(shell).toHaveAttribute("data-console-position", "half");
    await expect(page.getByRole("heading", { level: 1, name: "People" })).toBeVisible();

    await clickChartCoord(page, MOORING_COORDS[IDS.mooring115]);
    await expect(shell).toHaveAttribute("data-console-position", "half");
    await expect(page).toHaveURL(new RegExp(`/provincetown/console/moorings/${IDS.mooring115}$`));
    await expect(shell).toContainText("M-115");
    await expect(shell).toContainText(/Assigned/i);
    await expect(shell).toContainText("42.04801, -70.18240");

    await openPositionChooser(page);
    await expect(getPositionControl(page, "Visor")).toBeEnabled();
    await expect(getPositionControl(page, "Left side")).toBeEnabled();
  });

  test("[Tier 2] F4-T2-04 Admin opens Visor while non-admin customer and visitor preserve legacy mooring popup", async ({
    page,
    consoleApp,
  }) => {
    await consoleApp.gotoTown("/");
    await waitForChartReady(page);
    await clickChartCoord(page, MOORING_COORDS[IDS.mooring114]);
    await expect(getConsoleLocators(page).shell).toHaveAttribute("data-console-position", "visor");
    expect(await getPrimaryChartControl(page, "maplibregl-popup").count()).toBe(0);

    for (const p of ["customer", "visitor"] as const) {
      consoleApp.setPersona(p);
      await consoleApp.gotoTown("/");
      await waitForChartReady(page);

      await clickChartCoord(page, MOORING_COORDS[IDS.mooring114]);
      const popup = getPrimaryChartControl(page, "maplibregl-popup");
      await expect(popup).toBeVisible();
      await expect(popup).toContainText("M-114");
      expect(await getConsoleLocators(page).shell.count()).toBe(0);

      await clickChartCoord(page, WATER_COORDS.openLowerRight);
      await expect(popup).toBeHidden();
      expect(await getConsoleLocators(page).shell.count()).toBe(0);
    }
  });

  test("[Tier 2] F4-T2-05 Mooring selection and empty-water rules work after panning and zooming away from StartView", async ({
    page,
    consoleApp,
  }) => {
    await consoleApp.gotoTown("/");
    await waitForChartReady(page);
    const canvasBox = await getMapCanvasBox(page);

    const water0 = await getMooringScreenPoint(page, WATER_COORDS.openLowerRight);
    const panDx = -70;
    const panDy = -40;
    await page.mouse.move(water0.x, water0.y);
    await page.mouse.down();
    await page.mouse.move(water0.x + panDx, water0.y + panDy, { steps: 10 });
    await page.waitForTimeout(60);
    await page.mouse.up();

    await getPrimaryChartZoomIn(page).click();
    await page.waitForTimeout(550);

    const pt114T = transformPointAfterPanAndZoom(
      await getMooringScreenPoint(page, MOORING_COORDS[IDS.mooring114]),
      canvasBox,
      panDx,
      panDy,
      1,
    );
    const pt115T = transformPointAfterPanAndZoom(
      await getMooringScreenPoint(page, MOORING_COORDS[IDS.mooring115]),
      canvasBox,
      panDx,
      panDy,
      1,
    );
    const waterT = transformPointAfterPanAndZoom(water0, canvasBox, panDx, panDy, 1);

    const c114 = await measureMooringCentroid(page, {
      centerX: pt114T.x,
      centerY: pt114T.y,
      radiusPx: 26,
      kind: "available",
    });
    const c115 = await measureMooringCentroid(page, {
      centerX: pt115T.x,
      centerY: pt115T.y,
      radiusPx: 26,
      kind: "assigned",
    });

    const { shell } = getConsoleLocators(page);
    await page.mouse.click(Math.round(c114.x), Math.round(c114.y));
    await expect(shell).toHaveAttribute("data-console-position", "visor");
    await expect(shell).toContainText("M-114");

    await page.mouse.click(Math.round(c115.x), Math.round(c115.y));
    await expect(shell).toHaveAttribute("data-console-position", "visor");
    await expect(shell).toContainText("M-115");

    await page.mouse.click(Math.round(waterT.x), Math.round(waterT.y));
    await expect(shell).toHaveAttribute("data-console-position", "retracted");
  });

  test("[Tier 2] F4-T2-06 Re-clicking active mooring and clicking inside restrictedAreas polygon behaves as empty water", async ({
    page,
    consoleApp,
  }) => {
    await consoleApp.gotoTown("/");
    await waitForChartReady(page);
    const { shell } = getConsoleLocators(page);

    await clickChartCoord(page, MOORING_COORDS[IDS.mooring114]);
    await expect(shell).toHaveAttribute("data-console-position", "visor");
    await expect(shell).toContainText("M-114");

    await clickChartCoord(page, MOORING_COORDS[IDS.mooring114]);
    await expect(shell).toHaveAttribute("data-console-position", "visor");
    await expect(shell).toContainText("M-114");

    await clickChartCoord(page, WATER_COORDS.inRestrictedArea);
    await expect(shell).toHaveAttribute("data-console-position", "retracted");

    await clickChartCoord(page, MOORING_COORDS[IDS.mooring115]);
    await selectConsolePosition(page, "Half down");
    await clickChartCoord(page, WATER_COORDS.inRestrictedArea);
    await expect(shell).toHaveAttribute("data-console-position", "half");
    await expect(shell).toContainText("M-115");
  });
});
