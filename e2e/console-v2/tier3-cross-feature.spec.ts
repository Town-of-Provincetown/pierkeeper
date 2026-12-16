import type { Locator, Page } from "@playwright/test";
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
  getPrimaryChartAttribution,
  getPrimaryChartCanvas,
  getPrimaryChartControl,
  getPrimaryChartMapLayersButton,
  getPrimaryChartMarker,
  getPrimaryChartRegion,
  getPrimaryChartZoomIn,
  getPrimaryChartZoomOut,
  hitsConsoleAt,
  measureMooringCentroid,
  mouseDragGrip,
  openPositionChooser,
  probeConsoleGeometry,
  readPointerCoordsAt,
  releaseMouseDrag,
  releaseTouchDrag,
  selectConsolePosition,
  touchDragGrip,
  transformPointAfterPanAndZoom,
  waitForChartReady,
} from "./helpers";
import { IDS, MOORING_COORDS, START_VIEW, WATER_COORDS } from "./mockData";

async function focusPositionControlByKeyboard(page: Page, target: Locator): Promise<void> {
  const keys = [
    "ArrowDown",
    "ArrowDown",
    "ArrowDown",
    "ArrowDown",
    "ArrowDown",
    "ArrowRight",
    "ArrowRight",
    "ArrowRight",
    "ArrowRight",
    "ArrowRight",
    "ArrowUp",
    "ArrowUp",
    "ArrowUp",
    "ArrowUp",
    "ArrowUp",
    "ArrowLeft",
    "ArrowLeft",
    "ArrowLeft",
    "ArrowLeft",
    "ArrowLeft",
    "Tab",
    "Tab",
    "Tab",
    "Tab",
    "Tab",
    "Tab",
    "Tab",
    "Tab",
  ];
  for (const key of keys) {
    if (await target.evaluate((el) => document.activeElement === el)) return;
    await page.keyboard.press(key);
  }
}

test.describe("Tier 3: Pairwise Cross-Feature Integration Tests (F1-F8)", () => {
  test("[Tier 3] T3-01 (F1 x F3) Grip drag and keyboard 5-position cycle preserve <= 0.5 px centroid, zero canvas resize, and Full down control hiding", async ({
    page,
    consoleApp,
  }) => {
    test.setTimeout(90_000);
    await consoleApp.gotoTown("/");
    await waitForChartReady(page);

    const { shell, grip, recenterButton } = getConsoleLocators(page);
    await expect(shell).toHaveAttribute("data-console-position", "retracted");

    const canvasBox = await getMapCanvasBox(page);
    expect(canvasBox).toEqual({ x: 0, y: 0, width: 1440, height: 900 });
    const mapRegion = getPrimaryChartRegion(page).first();
    await expect(mapRegion).toBeVisible();
    const initialRegionBox = await mapRegion.boundingBox();
    expect(initialRegionBox).not.toBeNull();

    const pt114Start = await getMooringScreenPoint(page, MOORING_COORDS[IDS.mooring114]);
    const pt115Start = await getMooringScreenPoint(page, MOORING_COORDS[IDS.mooring115]);
    const waterStart = await getMooringScreenPoint(page, WATER_COORDS.openLowerRight);
    const panDx = -40;
    const panDy = 30;
    await page.mouse.move(Math.round(waterStart.x), Math.round(waterStart.y));
    await page.mouse.down();
    await page.mouse.move(Math.round(waterStart.x + panDx), Math.round(waterStart.y + panDy), { steps: 10 });
    await page.waitForTimeout(60);
    await page.mouse.up();
    await page.waitForTimeout(200);

    const baseline115 = await measureMooringCentroid(page, {
      centerX: pt115Start.x + panDx,
      centerY: pt115Start.y + panDy,
      radiusPx: 26,
      kind: "assigned",
    });
    expect(baseline115.pixelCount).toBeGreaterThanOrEqual(10);
    const beforeCoords = await readPointerCoordsAt(page, baseline115.x, baseline115.y);

    const c114 = await measureMooringCentroid(page, {
      centerX: pt114Start.x + panDx,
      centerY: pt114Start.y + panDy,
      radiusPx: 26,
      kind: "available",
    });
    expect(c114.pixelCount).toBeGreaterThanOrEqual(10);
    await page.mouse.click(Math.round(c114.x), Math.round(c114.y));
    await expect(shell).toHaveAttribute("data-console-position", "visor");

    const mapLayersBtn = getPrimaryChartMapLayersButton(page);
    const zoomIn = getPrimaryChartZoomIn(page);
    const zoomOut = getPrimaryChartZoomOut(page);
    for (const ctrl of [recenterButton, mapLayersBtn, zoomIn, zoomOut]) {
      await expect(ctrl).toBeVisible();
    }

    const assertNoResizeAndStable = async (checkExposed: boolean) => {
      for (let slice = 0; slice < 4; slice++) {
        await page.waitForTimeout(35);
        expect(await getMapCanvasBox(page)).toEqual(canvasBox);
        expect(await mapRegion.boundingBox()).toEqual(initialRegionBox);
      }
      if (checkExposed) {
        const cur115 = await measureMooringCentroid(page, {
          centerX: baseline115.x,
          centerY: baseline115.y,
          radiusPx: 20,
          kind: "assigned",
        });
        expect(cur115.pixelCount).toBeGreaterThanOrEqual(10);
        expect(Math.hypot(cur115.x - baseline115.x, cur115.y - baseline115.y)).toBeLessThanOrEqual(0.5);
        const curCoords = await readPointerCoordsAt(page, baseline115.x, baseline115.y);
        expect(curCoords.dd).toBe(beforeCoords.dd);
      }
    };

    // Visor (current)
    await assertNoResizeAndStable(true);

    // Mouse grip drag -> Half down
    await mouseDragGrip(page, { x: 720, y: 450 }, { release: false });
    await expect(shell).toHaveAttribute("data-console-preview", "half");
    await releaseMouseDrag(page);
    await expect(shell).toHaveAttribute("data-console-position", "half");
    const previewAfterHalf = await shell.getAttribute("data-console-preview");
    expect(previewAfterHalf === null || previewAfterHalf === "").toBe(true);
    await assertNoResizeAndStable(true);
    await expect(recenterButton).toBeVisible();
    await expect(mapLayersBtn).toBeVisible();

    // Keyboard -> Full down
    await grip.focus();
    await page.keyboard.press("Enter");
    const fullCtrl = getPositionControl(page, "Full down");
    await expect(fullCtrl).toBeVisible();
    await focusPositionControlByKeyboard(page, fullCtrl);
    await expect(fullCtrl).toBeFocused();
    await page.keyboard.press("Enter");
    await expect(shell).toHaveAttribute("data-console-position", "full");
    await expect(shell).toHaveAttribute("data-console-full", "true");
    await assertNoResizeAndStable(false);
    for (const ctrl of [recenterButton, mapLayersBtn, zoomIn, zoomOut]) {
      await expect(ctrl).toBeHidden();
    }
    await expect(getPrimaryChartAttribution(page)).toBeAttached();

    // Mouse grip drag -> Left side
    await mouseDragGrip(page, { x: 120, y: 320 }, { release: false });
    await expect(shell).toHaveAttribute("data-console-preview", "left");
    await releaseMouseDrag(page);
    await expect(shell).toHaveAttribute("data-console-position", "left");
    const fullAfterLeft = await shell.getAttribute("data-console-full");
    expect(fullAfterLeft === null || fullAfterLeft === "false" || fullAfterLeft === "").toBe(true);
    await expect(recenterButton).toBeVisible();
    await expect(mapLayersBtn).toBeVisible();
    await assertNoResizeAndStable(true);

    // Keyboard -> Retracted
    await grip.focus();
    await page.keyboard.press("Enter");
    const retCtrl = getPositionControl(page, "Retracted");
    await expect(retCtrl).toBeVisible();
    await focusPositionControlByKeyboard(page, retCtrl);
    await expect(retCtrl).toBeFocused();
    await page.keyboard.press("Space");
    await expect(shell).toHaveAttribute("data-console-position", "retracted");
    await expect(recenterButton).toBeVisible();
    await expect(mapLayersBtn).toBeVisible();
    await assertNoResizeAndStable(true);
  });

  test("[Tier 3] T3-02 (F2 x F4) Chart mooring swap keeps Left side geometry while empty water keeps Left side and retracts Visor", async ({
    page,
    consoleApp,
  }) => {
    await consoleApp.gotoTown("/");
    await waitForChartReady(page);

    const { shell, selectionActions } = getConsoleLocators(page);
    await expect(shell).toHaveAttribute("data-console-position", "retracted");

    const pt114 = await getMooringScreenPoint(page, MOORING_COORDS[IDS.mooring114]);
    const pt115 = await getMooringScreenPoint(page, MOORING_COORDS[IDS.mooring115]);
    const base114 = await captureCanvasPatch(page, pt114.x, pt114.y, 22);
    const base115 = await captureCanvasPatch(page, pt115.x, pt115.y, 22);

    await page.mouse.click(Math.round(pt114.x), Math.round(pt114.y));
    await expect(shell).toHaveAttribute("data-console-position", "visor");
    await expect(page).toHaveURL(new RegExp(`/provincetown/console/moorings/${IDS.mooring114}$`));
    await expect(shell).toContainText("M-114");
    expect(await getPrimaryChartControl(page, "maplibregl-popup").count()).toBe(0);

    const visorGeo = await probeConsoleGeometry(page);
    expect(visorGeo.centerBottomRatio).toBeGreaterThanOrEqual(0.18);
    expect(visorGeo.centerBottomRatio).toBeLessThanOrEqual(0.34);

    const highlight114 = await captureCanvasPatch(page, pt114.x, pt114.y, 22);
    expect(countPatchDiffPixels(base114, highlight114)).toBeGreaterThanOrEqual(15);

    await selectConsolePosition(page, "Left side");
    const leftGeo = await probeConsoleGeometry(page);
    expect(leftGeo.drawerRightRatio).toBeGreaterThanOrEqual(0.28);
    expect(leftGeo.drawerRightRatio).toBeLessThanOrEqual(0.38);
    expect(leftGeo.pillBox).not.toBeNull();
    expect(leftGeo.pillBox!.y).toBeLessThan(80);

    const sidebar = page.locator("aside#admin-sidebar");
    if ((await sidebar.count()) > 0) {
      await expect(sidebar).toBeHidden();
    }
    expect(await hitsConsoleAt(page, pt115.x, pt115.y)).toBe(false);

    // Click M-115 on exposed chart -> swaps record keeping Left side
    await page.mouse.click(Math.round(pt115.x), Math.round(pt115.y));
    await expect(shell).toHaveAttribute("data-console-position", "left");
    await expect(page).toHaveURL(new RegExp(`/provincetown/console/moorings/${IDS.mooring115}$`));
    await expect(shell).toContainText("M-115");
    await expect(shell).toContainText("Assigned");
    await expect(shell).toContainText("Set in service");
    await expect(shell).toContainText("42.04801, -70.18240");

    const cleared114 = await captureCanvasPatch(page, pt114.x, pt114.y, 22);
    const highlight115 = await captureCanvasPatch(page, pt115.x, pt115.y, 22);
    expect(countPatchDiffPixels(base114, cleared114)).toBeLessThanOrEqual(2);
    expect(countPatchDiffPixels(base115, highlight115)).toBeGreaterThanOrEqual(15);

    // Empty water in Left side keeps record, position, and highlight
    await clickChartCoord(page, WATER_COORDS.openLowerRight);
    await expect(shell).toHaveAttribute("data-console-position", "left");
    await expect(page).toHaveURL(new RegExp(`/provincetown/console/moorings/${IDS.mooring115}$`));
    await expect(shell).toContainText("M-115");
    const still115 = await captureCanvasPatch(page, pt115.x, pt115.y, 22);
    expect(countPatchDiffPixels(base115, still115)).toBeGreaterThanOrEqual(15);

    // Move to Visor -> empty water retracts and clears highlight and selection actions
    await selectConsolePosition(page, "Visor");
    await expect(shell).toHaveAttribute("data-console-position", "visor");
    await expect(shell).toContainText("M-115");

    await clickChartCoord(page, WATER_COORDS.openLowerRight);
    await expect(shell).toHaveAttribute("data-console-position", "retracted");
    const cleared115 = await captureCanvasPatch(page, pt115.x, pt115.y, 22);
    expect(countPatchDiffPixels(base115, cleared115)).toBeLessThanOrEqual(2);
    if ((await selectionActions.count()) > 0) {
      await expect(selectionActions).toBeHidden();
    } else {
      expect(await selectionActions.count()).toBe(0);
    }

    await openPositionChooser(page);
    await expect(getPositionControl(page, "Visor")).toBeDisabled();
    await expect(getPositionControl(page, "Left side")).toBeDisabled();
  });

  test("[Tier 3] T3-03 (F4 x F5) Chart selection, Moorings breadcrumb Visor/Left side -> Half down, ?view=assigned preservation, and Back/Forward", async ({
    page,
    consoleApp,
  }) => {
    await consoleApp.gotoTown("/");
    await waitForChartReady(page);

    const { shell } = getConsoleLocators(page);
    await expect(shell).toHaveAttribute("data-console-position", "retracted");

    await clickChartCoord(page, MOORING_COORDS[IDS.mooring114]);
    await expect(shell).toHaveAttribute("data-console-position", "visor");
    await expect(page).toHaveURL(new RegExp(`/provincetown/console/moorings/${IDS.mooring114}$`));

    const bc114 = getBreadcrumb(page);
    await expect(bc114).toBeVisible();
    await expect(shell).toBeVisible();
    await expect(bc114).toContainText(/Moorings\s*›\s*M-114/);
    const bcBox = await bc114.boundingBox();
    const shellBox = await shell.boundingBox();
    expect(bcBox).not.toBeNull();
    expect(shellBox).not.toBeNull();
    expect(bcBox!.x).toBeLessThan(shellBox!.x + shellBox!.width * 0.65);

    // Visor -> Half down via Moorings breadcrumb
    await bc114.getByRole("link", { name: "Moorings", exact: true }).click();
    await expect(shell).toHaveAttribute("data-console-position", "half");
    await expect(page).toHaveURL(/\/provincetown\/console\/moorings$/);
    await expect(page.locator("aside#admin-sidebar")).toBeVisible();
    await expect(page.getByRole("heading", { level: 1, name: "Moorings" })).toBeVisible();

    // Filter index to Assigned saved view
    const assignedTab = page.getByRole("tab", { name: /^Assigned\b/i });
    await expect(assignedTab).toBeVisible();
    await assignedTab.click();
    await expect(page).toHaveURL(/\/provincetown\/console\/moorings\?view=assigned$/);
    await expect(assignedTab).toHaveAttribute("aria-selected", "true");

    // Open M-115 from filtered Moorings index
    await page.getByRole("link", { name: "M-115" }).first().click();
    await expect(page).toHaveURL(new RegExp(`/provincetown/console/moorings/${IDS.mooring115}(?:$|\\?)`));
    const bc115 = getBreadcrumb(page);
    await expect(bc115).toContainText(/Moorings\s*›\s*M-115/);
    await expect(bc115.getByRole("link", { name: "Moorings", exact: true })).toHaveAttribute(
      "href",
      /\/provincetown\/console\/moorings\?view=assigned$/,
    );

    // Move to Left side and return via breadcrumb -> Half down preserving ?view=assigned
    await selectConsolePosition(page, "Left side");
    await expect(shell).toHaveAttribute("data-console-position", "left");
    await expect(bc115).toBeVisible();
    await expect(bc115.getByRole("link", { name: "Moorings", exact: true })).toHaveAttribute(
      "href",
      /\/provincetown\/console\/moorings\?view=assigned$/,
    );

    await bc115.getByRole("link", { name: "Moorings", exact: true }).click();
    await expect(shell).toHaveAttribute("data-console-position", "half");
    await expect(page).toHaveURL(/\/provincetown\/console\/moorings\?view=assigned$/);
    await expect(page.getByRole("tab", { name: /^Assigned\b/i })).toHaveAttribute("aria-selected", "true");

    // Browser Back & Forward
    await page.goBack({ waitUntil: "commit" });
    await expect(page).toHaveURL(new RegExp(`/provincetown/console/moorings/${IDS.mooring115}(?:$|\\?)`));
    await expect(shell).toContainText("M-115");
    const bcBack = getBreadcrumb(page);
    await expect(bcBack).toContainText(/Moorings\s*›\s*M-115/);
    await expect(bcBack.getByRole("link", { name: "Moorings", exact: true })).toHaveAttribute(
      "href",
      /\/provincetown\/console\/moorings\?view=assigned$/,
    );

    await page.goForward({ waitUntil: "commit" });
    await expect(page).toHaveURL(/\/provincetown\/console\/moorings\?view=assigned$/);
    await expect(shell).toHaveAttribute("data-console-position", "half");
    await expect(page.getByRole("tab", { name: /^Assigned\b/i })).toHaveAttribute("aria-selected", "true");
  });

  test("[Tier 3] T3-04 (F3 x F5) Pan/zoom primary chart stays fixed across multi-route Console navigation including /console/harbor, then Recenter restores StartView", async ({
    page,
    consoleApp,
  }) => {
    test.setTimeout(90_000);
    await consoleApp.gotoTown("/");
    await waitForChartReady(page);

    const { shell, recenterButton } = getConsoleLocators(page);
    await expect(shell).toHaveAttribute("data-console-position", "retracted");

    const canvasBox = await getMapCanvasBox(page);
    expect(canvasBox).toEqual({ x: 0, y: 0, width: 1440, height: 900 });
    const pt114Start = await getMooringScreenPoint(page, MOORING_COORDS[IDS.mooring114]);
    const pt115Start = await getMooringScreenPoint(page, MOORING_COORDS[IDS.mooring115]);
    const water0 = await getMooringScreenPoint(page, WATER_COORDS.openLowerRight);

    const panDx = -60;
    const panDy = -15;
    await page.mouse.move(Math.round(water0.x), Math.round(water0.y));
    await page.mouse.down();
    await page.mouse.move(Math.round(water0.x + panDx), Math.round(water0.y + panDy), { steps: 10 });
    await page.waitForTimeout(60);
    await page.mouse.up();
    await page.waitForTimeout(200);

    await getPrimaryChartZoomIn(page).click();
    await page.waitForTimeout(550);

    const pt115Moved = transformPointAfterPanAndZoom(pt115Start, canvasBox, panDx, panDy, 1);
    const panned115 = await measureMooringCentroid(page, {
      centerX: pt115Moved.x,
      centerY: pt115Moved.y,
      radiusPx: 26,
      kind: "assigned",
    });
    expect(panned115.pixelCount).toBeGreaterThanOrEqual(10);

    const shiftedCenter = await readPointerCoordsAt(page, 720, 450);
    expect(
      Math.hypot(shiftedCenter.lat - START_VIEW.centerLat, shiftedCenter.lng - START_VIEW.centerLng),
    ).toBeGreaterThan(0.0003);

    await selectConsolePosition(page, "Half down");
    const sidebar = page.locator("aside#admin-sidebar");
    await expect(sidebar).toBeVisible();

    const checkPannedUnchanged = async () => {
      expect(await getMapCanvasBox(page)).toEqual(canvasBox);
      expect(await page.locator('[data-testid="map-frame-park"] .maplibregl-canvas').count()).toBe(0);
      expect(await page.locator('[data-testid="tideline-chart-backdrop"]').count()).toBe(0);
      const cur = await measureMooringCentroid(page, {
        centerX: panned115.x,
        centerY: panned115.y,
        radiusPx: 20,
        kind: "assigned",
      });
      expect(cur.pixelCount).toBeGreaterThanOrEqual(10);
      expect(Math.hypot(cur.x - panned115.x, cur.y - panned115.y)).toBeLessThanOrEqual(0.5);
    };

    // Route 1: /console/moorings
    await sidebar.getByRole("link", { name: "Moorings", exact: true }).click();
    await expect(page).toHaveURL(/\/provincetown\/console\/moorings$/);
    await checkPannedUnchanged();

    // Route 2: /console/moorings/:id (inline <main> map)
    await page.getByRole("link", { name: "M-114" }).first().click();
    await expect(page).toHaveURL(new RegExp(`/provincetown/console/moorings/${IDS.mooring114}(?:$|\\?)`));
    await expect(getBreadcrumb(page)).toContainText(/Moorings\s*›\s*M-114/);
    await expect(getPrimaryChartCanvas(page)).toHaveCount(1);
    await checkPannedUnchanged();

    // Route 3: /console/harbor (AdminHarbor inline Harbor editor map outside <main>)
    await sidebar.getByRole("link", { name: "Harbor settings", exact: true }).click();
    await expect(page).toHaveURL(/\/provincetown\/console\/harbor$/);
    await expect(page.getByRole("heading", { level: 1, name: "Manage harbor" })).toBeVisible();
    await expect(page.locator('[aria-label="Harbor editor map"]')).toBeVisible();
    await expect(getPrimaryChartCanvas(page)).toHaveCount(1);
    await expect(getPrimaryChartRegion(page)).toHaveCount(1);
    await checkPannedUnchanged();

    // Click primary Recenter while on /console/harbor in Half down
    await expect(recenterButton).toBeVisible();
    await recenterButton.click();
    await page.waitForTimeout(650);
    await expect(shell).toHaveAttribute("data-console-position", "half");
    await expect(page).toHaveURL(/\/provincetown\/console\/harbor$/);

    const recentered115 = await measureMooringCentroid(page, {
      centerX: pt115Start.x,
      centerY: pt115Start.y,
      radiusPx: 22,
      kind: "assigned",
    });
    expect(recentered115.pixelCount).toBeGreaterThanOrEqual(10);
    expect(Math.hypot(recentered115.x - pt115Start.x, recentered115.y - pt115Start.y)).toBeLessThanOrEqual(2.5);

    // Retract to inspect StartView center & M-114, then reopen Half down verifying zero Console-move drift
    await selectConsolePosition(page, "Retracted");
    const recenteredCenter = await readPointerCoordsAt(page, 720, 450);
    expect(Math.abs(recenteredCenter.lat - START_VIEW.centerLat)).toBeLessThan(0.0003);
    expect(Math.abs(recenteredCenter.lng - START_VIEW.centerLng)).toBeLessThan(0.0003);

    const recentered114 = await measureMooringCentroid(page, {
      centerX: pt114Start.x,
      centerY: pt114Start.y,
      radiusPx: 22,
      kind: "available",
    });
    expect(recentered114.pixelCount).toBeGreaterThanOrEqual(10);
    expect(Math.hypot(recentered114.x - pt114Start.x, recentered114.y - pt114Start.y)).toBeLessThanOrEqual(2.5);

    await selectConsolePosition(page, "Half down");
    const afterMove115 = await measureMooringCentroid(page, {
      centerX: recentered115.x,
      centerY: recentered115.y,
      radiusPx: 20,
      kind: "assigned",
    });
    expect(afterMove115.pixelCount).toBeGreaterThanOrEqual(10);
    expect(Math.hypot(afterMove115.x - recentered115.x, afterMove115.y - recentered115.y)).toBeLessThanOrEqual(0.5);
  });

  test("[Tier 3] T3-05 (F1 x F6) Unsaved M-114 drafts survive grip retract, Retracted selection actions, and all 5 positions with 0 committed PUTs", async ({
    page,
    consoleApp,
  }) => {
    consoleApp.allowExpectedHttpError(422, "/admin/moorings/");

    let committedPutCount = 0;
    let geomPutCount = 0;
    let inspectionPostCount = 0;

    page.on("request", (req) => {
      if (req.method() === "PUT" && req.url().includes(`/admin/moorings/${IDS.mooring114}`)) {
        const body = req.postDataJSON() as { geom?: unknown } | null;
        if (body && body.geom !== undefined) {
          geomPutCount += 1;
        }
      }
      if (req.method() === "POST" && req.url().includes(`/admin/moorings/${IDS.mooring114}/inspections`)) {
        inspectionPostCount += 1;
      }
    });
    page.on("response", (res) => {
      if (
        res.request().method() === "PUT" &&
        res.url().includes(`/admin/moorings/${IDS.mooring114}`) &&
        res.status() >= 200 &&
        res.status() < 300
      ) {
        committedPutCount += 1;
      }
    });

    await page.route(`**/api/v1/admin/moorings/${IDS.mooring114}`, async (route) => {
      if (route.request().method() === "PUT") {
        await route.fulfill({
          status: 422,
          contentType: "application/json",
          body: JSON.stringify({ message: "Hold unsaved draft", field: "tackle_note" }),
        });
        return;
      }
      await route.fallback();
    });

    await consoleApp.gotoTown(`/console/moorings/${IDS.mooring114}`);
    await waitForChartReady(page);

    const { shell, selectionActions } = getConsoleLocators(page);
    await expect(shell).toHaveAttribute("data-console-position", "half");

    await page.getByRole("button", { name: "Edit" }).first().click();
    const tackleInput = page.locator("#mooring-field-tackle_note");
    await expect(tackleInput).toBeVisible();
    await tackleInput.fill("Unsaved 650 lb grip draft");

    await page.getByRole("button", { name: "Log inspection" }).click();
    const inspNotes = page.locator("#inspection-notes");
    await expect(inspNotes).toBeVisible();
    await inspNotes.fill("Unsaved grip cycle inspection note");

    // Grip drag to Retracted
    await mouseDragGrip(page, { x: 720, y: 40 }, { release: false });
    await expect(shell).toHaveAttribute("data-console-preview", "retracted");
    await releaseMouseDrag(page);
    await expect(shell).toHaveAttribute("data-console-position", "retracted");

    await expect(selectionActions).toBeVisible();
    await expect(selectionActions).toContainText("M-114");
    expect(await selectionActions.locator("button, a").count()).toBeGreaterThanOrEqual(1);

    // Cycle remaining positions mixing chooser select and grip drag
    await selectConsolePosition(page, "Visor");
    await expect(shell).toContainText("M-114");

    await mouseDragGrip(page, { x: 120, y: 320 }, { release: false });
    await expect(shell).toHaveAttribute("data-console-preview", "left");
    await releaseMouseDrag(page);
    await expect(shell).toHaveAttribute("data-console-position", "left");

    await mouseDragGrip(page, { x: 720, y: 780 }, { release: false });
    await expect(shell).toHaveAttribute("data-console-preview", "full");
    await releaseMouseDrag(page);
    await expect(shell).toHaveAttribute("data-console-position", "full");

    await selectConsolePosition(page, "Half down");
    await expect(shell).toHaveAttribute("data-console-position", "half");

    await expect(page.locator("#mooring-field-tackle_note")).toHaveValue("Unsaved 650 lb grip draft");
    await expect(page.locator("#inspection-notes")).toHaveValue("Unsaved grip cycle inspection note");
    expect(committedPutCount).toBe(0);
    expect(geomPutCount).toBe(0);
    expect(inspectionPostCount).toBe(0);
    expect(consoleApp.state.moorings.find((m) => m.id === IDS.mooring114)?.fieldValues.tackle_note).toBe(
      "500 lb mushroom, 3/4 in chain",
    );
  });

  test("[Tier 3] T3-06 (F5 x F6) Three-record cross-type draft isolation across breadcrumbs, Moorings index, and sidebar (M-114, M-115, AdminReview 2026-0041)", async ({
    page,
    consoleApp,
  }) => {
    test.setTimeout(90_000);
    consoleApp.allowExpectedHttpError(422, "/admin/moorings/");
    let appSubmitPosts = 0;

    page.on("request", (req) => {
      if (req.method() === "POST" && /\/admin\/applications\/.+\/(grant|propose)$/.test(req.url())) {
        appSubmitPosts += 1;
      }
    });

    await page.route("**/api/v1/admin/moorings/*", async (route) => {
      if (route.request().method() === "PUT") {
        await route.fulfill({
          status: 422,
          contentType: "application/json",
          body: JSON.stringify({ message: "Hold unsaved draft", field: "tackle_note" }),
        });
        return;
      }
      await route.fallback();
    });

    await consoleApp.gotoTown(`/console/moorings/${IDS.mooring114}`);
    await waitForChartReady(page);

    const { shell } = getConsoleLocators(page);
    await expect(shell).toHaveAttribute("data-console-position", "half");

    await page.getByRole("button", { name: "Edit" }).first().click();
    await expect(page.locator("#mooring-field-tackle_note")).toBeVisible();
    await page.locator("#mooring-field-tackle_note").fill("M-114 breadcrumb draft");

    // Visor -> Moorings breadcrumb -> Half down
    await selectConsolePosition(page, "Visor");
    const bc114 = getBreadcrumb(page);
    await expect(bc114).toBeVisible();
    await expect(bc114).toContainText(/Moorings\s*›\s*M-114/);
    await bc114.getByRole("link", { name: "Moorings", exact: true }).click();
    await expect(page).toHaveURL(/\/provincetown\/console\/moorings$/);
    await expect(shell).toHaveAttribute("data-console-position", "half");

    // Open M-115 and verify zero bleed from M-114
    await page.getByRole("link", { name: "M-115" }).first().click();
    await expect(page).toHaveURL(new RegExp(`/provincetown/console/moorings/${IDS.mooring115}(?:$|\\?)`));
    await expect(shell).toContainText("750 lb mushroom, inspected 2026");
    await expect(shell).not.toContainText("M-114 breadcrumb draft");

    await page.getByRole("button", { name: "Edit" }).first().click();
    await expect(page.locator("#mooring-field-tackle_note")).toBeVisible();
    await page.locator("#mooring-field-tackle_note").fill("M-115 isolated draft");

    // Navigate via sidebar Permits & applications -> 2026-0041 -> AdminReview
    await page.locator("aside#admin-sidebar").getByRole("link", { name: "Permits & applications", exact: true }).click();
    await expect(page).toHaveURL(/\/provincetown\/console\/permits/);
    await page.getByRole("link", { name: /2026-0041/i }).first().click();
    await expect(page).toHaveURL(new RegExp(`/provincetown/console/applications/${IDS.appPending}(?:$|\\?)`));
    await expect(page.locator("#grant-specialConditions")).toBeVisible();
    await page.locator("#grant-specialConditions").fill("Verify pennant shackle before June 1");

    // Return to M-114, M-115, and AdminReview confirming all 3 drafts survived without bleed
    await clickChartCoord(page, MOORING_COORDS[IDS.mooring114]);
    await expect(page).toHaveURL(new RegExp(`/provincetown/console/moorings/${IDS.mooring114}$`));
    await expect(page.locator("#mooring-field-tackle_note")).toHaveValue("M-114 breadcrumb draft");

    await clickChartCoord(page, MOORING_COORDS[IDS.mooring115]);
    await expect(page).toHaveURL(new RegExp(`/provincetown/console/moorings/${IDS.mooring115}$`));
    await expect(page.locator("#mooring-field-tackle_note")).toHaveValue("M-115 isolated draft");

    await page.goBack({ waitUntil: "commit" });
    await expect(page).toHaveURL(new RegExp(`/provincetown/console/moorings/${IDS.mooring114}$`));
    await page.goBack({ waitUntil: "commit" });
    await expect(page).toHaveURL(new RegExp(`/provincetown/console/applications/${IDS.appPending}(?:$|\\?)`));
    await expect(page.locator("#grant-specialConditions")).toHaveValue("Verify pennant shackle before June 1");

    expect(appSubmitPosts).toBe(0);
    expect(consoleApp.state.moorings.find((m) => m.id === IDS.mooring114)?.fieldValues.tackle_note).toBe(
      "500 lb mushroom, 3/4 in chain",
    );
    expect(consoleApp.state.moorings.find((m) => m.id === IDS.mooring115)?.fieldValues.tackle_note).toBe(
      "750 lb mushroom, inspected 2026",
    );
  });

  test("[Tier 3] T3-07 (F4 x F7) Move mooring placement precedence over Visor empty-water retraction, marker pixel invariance, and Cancel with 0 PUTs", async ({
    page,
    consoleApp,
  }) => {
    let m114PutCount = 0;
    page.on("request", (req) => {
      if (req.method() === "PUT" && req.url().includes(`/admin/moorings/${IDS.mooring114}`)) {
        m114PutCount += 1;
      }
    });

    await consoleApp.gotoTown("/");
    await waitForChartReady(page);

    const { shell, placementBar, selectionActions } = getConsoleLocators(page);
    await expect(shell).toHaveAttribute("data-console-position", "retracted");

    await clickChartCoord(page, MOORING_COORDS[IDS.mooring114]);
    await expect(shell).toHaveAttribute("data-console-position", "visor");
    await expect(page).toHaveURL(new RegExp(`/provincetown/console/moorings/${IDS.mooring114}$`));

    const moveBtn = page.getByRole("button", { name: "Move mooring" });
    if (!(await moveBtn.isVisible())) {
      await selectConsolePosition(page, "Half down");
      await expect(moveBtn).toBeVisible();
      await moveBtn.click();
      await selectConsolePosition(page, "Visor");
    } else {
      await moveBtn.click();
    }
    await expect(shell).toHaveAttribute("data-console-position", "visor");

    // Water click in Visor previews placement without retracting Visor
    const valPromise = page.waitForResponse(
      (res) => res.url().includes("/moorings/validate") && res.request().method() === "POST",
    );
    const spotPt = await clickChartCoord(page, WATER_COORDS.validMoveSpot);
    await valPromise;

    await expect(shell).toHaveAttribute("data-console-position", "visor");
    await expect(shell).toContainText("M-114");
    await expect(placementBar).toBeVisible();
    await expect(placementBar).toContainText("42.04711");
    await expect(placementBar).toContainText("-70.18586");
    await expect(placementBar).toContainText(/Valid/i);

    const marker = getPrimaryChartMarker(page);
    await expect(marker).toBeVisible();
    const initialMarkerBox = await marker.boundingBox();
    expect(initialMarkerBox).not.toBeNull();
    const markerCenterX = initialMarkerBox!.x + initialMarkerBox!.width / 2;
    const markerCenterY = initialMarkerBox!.y + initialMarkerBox!.height / 2;
    expect(Math.hypot(markerCenterX - spotPt.x, markerCenterY - spotPt.y)).toBeLessThanOrEqual(16);

    // Cycle Left side and Half down verifying marker pixel invariance
    for (const pos of ["Left side", "Half down"] as const) {
      await selectConsolePosition(page, pos);
      await expect(placementBar).toBeVisible();
      await expect(placementBar).toContainText("42.04711");
      await expect(placementBar).toContainText("-70.18586");
      await expect(marker).toBeVisible();
      const curBox = await marker.boundingBox();
      expect(curBox).not.toBeNull();
      expect(Math.abs(curBox!.x - initialMarkerBox!.x)).toBeLessThanOrEqual(1);
      expect(Math.abs(curBox!.y - initialMarkerBox!.y)).toBeLessThanOrEqual(1);
    }

    // Return to Visor and Cancel -> 0 PUTs, restores original coordinates
    await selectConsolePosition(page, "Visor");
    await placementBar.getByRole("button", { name: "Cancel" }).click();
    await expect(placementBar).toBeHidden();
    await expect(getPrimaryChartMarker(page)).toHaveCount(0);
    expect(m114PutCount).toBe(0);
    await expect(shell).toContainText("42.04860");
    await expect(shell).toContainText("-70.18568");

    // Normal F4 empty-water retraction resumes after Cancel
    await clickChartCoord(page, WATER_COORDS.openLowerRight);
    await expect(shell).toHaveAttribute("data-console-position", "retracted");
    if ((await selectionActions.count()) > 0) {
      await expect(selectionActions).toBeHidden();
    } else {
      expect(await selectionActions.count()).toBe(0);
    }
  });

  test("[Tier 3] T3-08 (F6 x F7) Concurrent M-114 move and form draft isolated from M-115 move Confirm (PUT HTTP 204)", async ({
    page,
    consoleApp,
  }) => {
    let m114PutCount = 0;
    let m114InspPostCount = 0;
    page.on("request", (req) => {
      if (req.method() === "PUT" && req.url().includes(`/admin/moorings/${IDS.mooring114}`)) {
        m114PutCount += 1;
      }
      if (req.method() === "POST" && req.url().includes(`/admin/moorings/${IDS.mooring114}/inspections`)) {
        m114InspPostCount += 1;
      }
    });

    await consoleApp.gotoTown(`/console/moorings/${IDS.mooring114}`);
    await waitForChartReady(page);

    const { shell, placementBar } = getConsoleLocators(page);
    await expect(shell).toHaveAttribute("data-console-position", "half");

    // Unsaved explicit-submit inspection note + live-chart move draft on M-114
    await page.getByRole("button", { name: "Log inspection" }).click();
    await expect(page.locator("#inspection-notes")).toBeVisible();
    await page.locator("#inspection-notes").fill("Pre-move chain check M-114");

    await page.getByRole("button", { name: "Move mooring" }).click();
    const val114 = page.waitForResponse(
      (res) => res.url().includes("/moorings/validate") && res.request().method() === "POST",
    );
    await clickChartCoord(page, WATER_COORDS.validMoveSpot);
    await val114;
    await expect(placementBar).toBeVisible();
    await expect(placementBar).toContainText("42.04711");
    await expect(placementBar).toContainText("-70.18586");

    // Switch to M-115 via chart click -> zero placement bleed
    await clickChartCoord(page, MOORING_COORDS[IDS.mooring115]);
    await expect(page).toHaveURL(new RegExp(`/provincetown/console/moorings/${IDS.mooring115}$`));
    await expect(shell).toHaveAttribute("data-console-position", "half");
    await expect(shell).toContainText("M-115");
    await expect(placementBar).toBeHidden();

    // Move M-115 -> openLowerRight -> Confirm (PUT HTTP 204)
    await page.getByRole("button", { name: "Move mooring" }).click();
    const val115 = page.waitForResponse(
      (res) => res.url().includes("/moorings/validate") && res.request().method() === "POST",
    );
    await clickChartCoord(page, WATER_COORDS.openLowerRight);
    await val115;
    await expect(placementBar).toBeVisible();
    await expect(placementBar).toContainText("42.04698");
    await expect(placementBar).toContainText("-70.18252");
    await expect(placementBar).toContainText(/Valid/i);

    const putDone = page.waitForResponse(
      (res) => res.url().includes(`/admin/moorings/${IDS.mooring115}`) && res.request().method() === "PUT",
    );
    await placementBar.getByRole("button", { name: "Confirm" }).click();
    const putRes = await putDone;
    expect(putRes.status()).toBe(204);
    const putPayload = putRes.request().postDataJSON() as { geom?: { coordinates?: number[] } } | null;
    expect(putPayload?.geom?.coordinates).toBeDefined();
    expect(Math.abs(putPayload!.geom!.coordinates![0] - WATER_COORDS.openLowerRight[0])).toBeLessThan(0.0002);
    expect(Math.abs(putPayload!.geom!.coordinates![1] - WATER_COORDS.openLowerRight[1])).toBeLessThan(0.0002);

    await expect(placementBar).toBeHidden();
    await expect(getPrimaryChartMarker(page)).toHaveCount(0);
    await expect(shell).toContainText("42.04698");
    await expect(shell).toContainText("-70.18252");

    const openPt = await getMooringScreenPoint(page, WATER_COORDS.openLowerRight);
    await expect
      .poll(
        async () =>
          (
            await measureMooringCentroid(page, {
              centerX: openPt.x,
              centerY: openPt.y,
              radiusPx: 22,
              kind: "assigned",
            })
          ).pixelCount,
        { timeout: 5_000 },
      )
      .toBeGreaterThanOrEqual(10);

    // Return to M-114 via chart click -> both drafts survived with 0 M-114 mutations
    await clickChartCoord(page, MOORING_COORDS[IDS.mooring114]);
    await expect(page).toHaveURL(new RegExp(`/provincetown/console/moorings/${IDS.mooring114}$`));
    await expect(placementBar).toBeVisible();
    await expect(placementBar).toContainText("42.04711");
    await expect(placementBar).toContainText("-70.18586");
    await expect(getPrimaryChartMarker(page)).toHaveCount(1);
    await expect(page.locator("#inspection-notes")).toHaveValue("Pre-move chain check M-114");
    expect(m114PutCount).toBe(0);
    expect(m114InspPostCount).toBe(0);
    expect(consoleApp.state.moorings.find((m) => m.id === IDS.mooring114)?.geom.coordinates).toEqual(
      MOORING_COORDS[IDS.mooring114],
    );
  });

  test.describe("T3-09: envBanner + impersonating + CDP reduced motion & transparency", () => {
    test.use({
      envBanner: true,
      persona: "impersonating",
      reducedMotion: "reduce",
      reducedTransparency: "reduce",
    });

    test("[Tier 3] T3-09 (F2 x F8) envBanner, impersonation offsets, reduced motion/transparency, ARIA sidebar regions, and Esc layering", async ({
      page,
      consoleApp,
    }) => {
      await consoleApp.gotoTown("/");
      await waitForChartReady(page);

      const banner = page.locator('body > div[role="note"]');
      const impBar = page.getByRole("region", { name: "Impersonation status" });
      await expect(banner).toBeVisible();
      await expect(banner).toContainText("STAGING — E2E TEST");
      await expect(impBar).toBeVisible();
      const returnBtn = page.getByRole("button", { name: "Return to my account" });
      await expect(returnBtn).toBeVisible();

      const { shell, pill, grip } = getConsoleLocators(page);
      await expect(shell).toHaveAttribute("data-console-position", "retracted");
      await expect(pill).toBeVisible();
      await expect(grip).toBeVisible();

      const bannerBox = await banner.boundingBox();
      const impBox = await impBar.boundingBox();
      const pillInitBox = await pill.boundingBox();
      expect(bannerBox).not.toBeNull();
      expect(impBox).not.toBeNull();
      expect(pillInitBox).not.toBeNull();
      const topOffset = bannerBox!.height + impBox!.height;
      expect(pillInitBox!.y).toBeGreaterThanOrEqual(topOffset + 6);

      const cssVars = await page.evaluate(() => {
        const envH = getComputedStyle(document.documentElement).getPropertyValue("--env-banner-h").trim();
        const layoutEl = document.querySelector('[data-console-shell="true"], [data-floating-bar="true"]');
        const impH = layoutEl ? getComputedStyle(layoutEl).getPropertyValue("--impersonation-bar-h").trim() : "";
        return { envH, impH };
      });
      expect(cssVars.envH).toBe("22px");
      expect(parseFloat(cssVars.impH)).toBeGreaterThanOrEqual(Math.floor(impBox!.height) - 1);

      const pillStyles = await pill.evaluate((el) => {
        const cs = getComputedStyle(el);
        return {
          backgroundColor: cs.backgroundColor,
          borderColor: cs.borderColor,
          backdropFilter: cs.backdropFilter,
          transitionDuration: cs.transitionDuration,
          animationName: cs.animationName,
        };
      });
      expect(pillStyles.backgroundColor).toBe("rgb(251, 252, 251)");
      expect(pillStyles.borderColor).toBe("rgb(217, 224, 224)");
      expect(pillStyles.backdropFilter).toBe("none");
      expect(pillStyles.transitionDuration).toBe("0s");
      expect(pillStyles.animationName).toBe("none");

      const gripStyles = await grip.evaluate((el) => {
        const cs = getComputedStyle(el);
        return { transitionDuration: cs.transitionDuration, animationName: cs.animationName };
      });
      expect(gripStyles.transitionDuration).toBe("0s");
      expect(gripStyles.animationName).toBe("none");

      // Open Console to Half down
      await selectConsolePosition(page, "Half down");
      const panel = page.locator('[data-console-panel="true"]');
      await expect(pill).toBeVisible();
      await expect(panel).toBeVisible();
      const pillHalfBox = await pill.boundingBox();
      const panelHalfBox = await panel.boundingBox();
      expect(pillHalfBox).not.toBeNull();
      expect(panelHalfBox).not.toBeNull();
      expect(pillHalfBox!.y).toBeGreaterThanOrEqual(topOffset);
      expect(panelHalfBox!.y).toBeGreaterThanOrEqual(topOffset);

      await expect(returnBtn).toBeVisible();
      const returnBtnBox = await returnBtn.boundingBox();
      expect(returnBtnBox).not.toBeNull();
      const returnHitOk = await page.evaluate(
        ({ x, y }) => {
          const el = document.elementFromPoint(x, y);
          return Boolean(el && /Return to my account/i.test(el.textContent ?? ""));
        },
        { x: returnBtnBox!.x + returnBtnBox!.width / 2, y: returnBtnBox!.y + returnBtnBox!.height / 2 },
      );
      expect(returnHitOk).toBe(true);

      // Inspect Console panel surface below pill with INLINE_MAP_SCOPE guard
      const viewport = page.viewportSize() ?? { width: 1440, height: 900 };
      const panelSurface = await shell.evaluate(
        (root, { pillBottom, vw, vh }) => {
          const parseMaxDurationMs = (raw: string): number => {
            let maxMs = 0;
            for (const token of raw.split(",")) {
              const t = token.trim();
              if (!t) continue;
              const num = parseFloat(t);
              if (Number.isNaN(num)) continue;
              const ms = t.endsWith("ms") ? num : num * 1000;
              if (ms > maxMs) maxMs = ms;
            }
            return maxMs;
          };
          const INLINE_MAP_SCOPE =
            'main, [data-sheet-card="1"], [data-resident-sheet="1"], [aria-label="Harbor editor map"]';
          const x = Math.round(vw / 2);
          let panelHit: HTMLElement | null = null;
          for (let y = Math.ceil(pillBottom) + 8; y < Math.min(vh - 20, Math.ceil(pillBottom) + 240); y += 8) {
            const hit = document.elementFromPoint(x, y) as HTMLElement | null;
            if (
              hit &&
              (!hit.classList.contains("maplibregl-canvas") || hit.closest(INLINE_MAP_SCOPE) !== null) &&
              hit.closest('[data-console-shell="true"]') === root &&
              !hit.closest('[data-console-pill="true"]') &&
              !hit.closest('[data-console-grip="true"]')
            ) {
              panelHit = hit;
              break;
            }
          }
          if (!panelHit) return null;
          let bg = "";
          let anyBlur = false;
          let maxDurationMs = 0;
          let anyAnim = false;
          let cur: HTMLElement | null = panelHit;
          while (cur) {
            const rect = cur.getBoundingClientRect();
            const isPanelContainer = cur === root || (rect.width >= 300 && rect.height >= 80);
            if (
              isPanelContainer &&
              !cur.closest('[data-console-pill="true"]') &&
              !cur.closest('[data-console-grip="true"]')
            ) {
              const cs = getComputedStyle(cur);
              if (cs.backgroundColor && cs.backgroundColor !== "rgba(0, 0, 0, 0)") {
                bg = cs.backgroundColor;
              }
              if (cs.backdropFilter && cs.backdropFilter !== "none") {
                anyBlur = true;
              }
              const ms = parseMaxDurationMs(cs.transitionDuration);
              if (ms > maxDurationMs) maxDurationMs = ms;
              if (cs.animationName && cs.animationName !== "none") {
                anyAnim = true;
              }
            }
            if (cur === root) break;
            cur = cur.parentElement;
          }
          return { bg, anyBlur, maxDurationMs, anyAnim };
        },
        { pillBottom: pillHalfBox!.y + pillHalfBox!.height, vw: viewport.width, vh: viewport.height },
      );
      expect(panelSurface).not.toBeNull();
      expect(["rgb(251, 252, 251)", "rgb(237, 240, 239)"]).toContain(panelSurface!.bg);
      expect(panelSurface!.anyBlur).toBe(false);
      expect(panelSurface!.maxDurationMs).toBe(0);
      expect(panelSurface!.anyAnim).toBe(false);

      // Exact ARIA region landmarks in sidebar (zero .sr-only toContainText)
      const sidebar = page.locator('aside#admin-sidebar[aria-label="Admin pages"]');
      await expect(sidebar).toBeVisible();
      await expect(sidebar.getByRole("region", { name: "Helm Station", exact: true })).toBeVisible();
      await expect(sidebar.getByRole("region", { name: "Manifest", exact: true })).toBeVisible();
      await expect(sidebar.getByRole("region", { name: "Engine Room", exact: true })).toBeVisible();
      await expect(sidebar.getByRole("link", { name: "Kayak racks", exact: true })).toBeVisible();
      await expect(sidebar.getByRole("region", { name: "Platform", exact: true })).toHaveCount(0);
      await expect(sidebar.getByRole("region", { name: "Compliance", exact: true })).toHaveCount(0);
      await expect(sidebar.getByRole("region", { name: "Tracker", exact: true })).toHaveCount(0);

      // Esc modal layering: NotificationBell -> UniversalSearch -> Console retract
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
      await page.keyboard.press("Escape");
      await expect(searchDialog).toBeHidden();
      await expect(shell).toHaveAttribute("data-console-position", "half");
      await expect(searchBtn).toBeFocused();

      await page.keyboard.press("Escape");
      await expect(shell).toHaveAttribute("data-console-position", "retracted");
      await expect(banner).toBeVisible();
      await expect(impBar).toBeVisible();
    });
  });

  test.describe("T3-10: phone 390x844 touch + envBanner + impersonating + CG-2554 print", () => {
    test.use({
      viewport: { width: 390, height: 844 },
      hasTouch: true,
      envBanner: true,
      persona: "impersonating",
    });

    test("[Tier 3] T3-10 (F1 x F2 x F8) Phone 390x844 touch grip drag, readable Left side drawer, and CG-2554 @media print", async ({
      page,
      consoleApp,
    }) => {
      test.setTimeout(90_000);

      await consoleApp.gotoTown("/");
      await waitForChartReady(page);

      const banner = page.locator('body > div[role="note"]');
      const impBar = page.getByRole("region", { name: "Impersonation status" });
      const { shell, pill, grip } = getConsoleLocators(page);
      await expect(banner).toBeVisible();
      await expect(impBar).toBeVisible();
      await expect(shell).toHaveAttribute("data-console-position", "retracted");
      await expect(pill).toBeVisible();
      await expect(grip).toBeVisible();

      const bannerBox = await banner.boundingBox();
      const impBox = await impBar.boundingBox();
      const pillInitBox = await pill.boundingBox();
      const gripInitBox = await grip.boundingBox();
      expect(bannerBox).not.toBeNull();
      expect(impBox).not.toBeNull();
      expect(pillInitBox).not.toBeNull();
      expect(gripInitBox).not.toBeNull();
      const topOffset = bannerBox!.height + impBox!.height;
      expect(pillInitBox!.y).toBeGreaterThanOrEqual(topOffset);
      expect(gripInitBox!.height).toBeGreaterThanOrEqual(44);

      // Touch grip drag -> Half down
      await touchDragGrip(page, { x: 195, y: 422 }, { steps: 10, release: false });
      await expect(shell).toHaveAttribute("data-console-preview", "half");
      await releaseTouchDrag(page);
      await expect(shell).toHaveAttribute("data-console-position", "half");
      const previewCleared = await shell.getAttribute("data-console-preview");
      expect(previewCleared === null || previewCleared === "").toBe(true);
      expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);

      // Navigate via mobile menu -> Moorings -> M-115 -> Left side drawer
      await page.getByRole("button", { name: "Open admin menu" }).tap();
      const sidebar = page.locator("aside#admin-sidebar");
      await expect(sidebar).toBeVisible();
      await sidebar.getByRole("link", { name: "Moorings", exact: true }).tap();
      await expect(page).toHaveURL(/\/provincetown\/console\/moorings$/);
      await page.getByRole("link", { name: "M-115" }).first().tap();
      await expect(page).toHaveURL(new RegExp(`/provincetown/console/moorings/${IDS.mooring115}(?:$|\\?)`));

      await selectConsolePosition(page, "Left side");
      await expect(shell).toHaveAttribute("data-console-position", "left");

      // Verify Left side drawer readability, >= 44 px touch targets, zero clipping, and >= 60 px right strip
      await expect(shell).toContainText("M-115");
      await expect(shell).toContainText("Assigned");
      await expect(shell).toContainText("Set in service");
      await expect(shell).toContainText("42.04801, -70.18240");

      const leftGeo = await probeConsoleGeometry(page);
      expect(leftGeo.drawerRightPx).toBeGreaterThanOrEqual(240);
      expect(leftGeo.drawerRightPx).toBeLessThanOrEqual(328);
      expect(390 - leftGeo.drawerRightPx).toBeGreaterThanOrEqual(60);
      expect(leftGeo.pillBox).not.toBeNull();
      expect(leftGeo.pillBox!.y).toBeGreaterThanOrEqual(topOffset);
      expect(await hitsConsoleAt(page, 330, 488)).toBe(false);

      const metrics = await shell.evaluate((root) => {
        const docOverflow = document.documentElement.scrollWidth - document.documentElement.clientWidth;
        const breadcrumb = root.querySelector<HTMLElement>('nav[aria-label="Breadcrumb"]');
        const candidates = Array.from(root.querySelectorAll<HTMLElement>("*")).filter((el) => {
          if (el === root) return false;
          if (el.closest('[data-console-pill="true"]') || el.querySelector('[data-console-pill="true"]')) return false;
          const rect = el.getBoundingClientRect();
          if (rect.width < 200 || rect.width > 328 || rect.height < 200) return false;
          return breadcrumb ? el.contains(breadcrumb) : (el.textContent ?? "").includes("M-115");
        });
        const scrollers = candidates.filter((el) => /(auto|scroll)/i.test(getComputedStyle(el).overflowY));
        const pool = scrollers.length > 0 ? scrollers : candidates;
        pool.sort((a, b) => b.getBoundingClientRect().height - a.getBoundingClientRect().height);
        const drawer = pool[0] ?? null;
        const drawerRect = drawer ? drawer.getBoundingClientRect() : null;
        const drawerWidth = drawer ? drawer.clientWidth : 0;
        const drawerRight = drawerRect ? drawerRect.right : 0;
        const drawerOverflow = drawer ? drawer.scrollWidth - drawer.clientWidth : -1;

        const keyTexts = ["M-115", "Assigned", "Set in service", "42.04801, -70.18240"].map((label) => {
          if (!drawer || !drawerRect) return { label, found: false, right: 0 };
          const matches = Array.from(drawer.querySelectorAll<HTMLElement>("*")).filter((el) => {
            const rect = el.getBoundingClientRect();
            return rect.width > 0 && rect.height > 0 && (el.innerText ?? "").includes(label);
          });
          const deepest = matches[matches.length - 1] ?? null;
          const rect = deepest ? deepest.getBoundingClientRect() : null;
          return { label, found: Boolean(deepest), right: rect ? rect.right : 0 };
        });

        return {
          docOverflow,
          drawerFound: Boolean(drawer),
          drawerWidth,
          drawerRight,
          drawerOverflow,
          keyTexts,
        };
      });

      expect(metrics.docOverflow).toBeLessThanOrEqual(2);
      expect(metrics.drawerFound).toBe(true);
      expect(metrics.drawerWidth).toBeGreaterThanOrEqual(200);
      expect(metrics.drawerWidth).toBeLessThanOrEqual(328);
      expect(metrics.drawerOverflow).toBeLessThanOrEqual(2);

      for (const item of metrics.keyTexts) {
        expect(item.found, `Expected "${item.label}" visible inside Left side drawer`).toBe(true);
        expect(item.right, `Expected "${item.label}" not clipped past Left side drawer`).toBeLessThanOrEqual(
          metrics.drawerRight + 2,
        );
      }

      const breadcrumbLink = getBreadcrumb(page).getByRole("link").first();
      await expect(breadcrumbLink).toBeVisible();
      const breadcrumbLinkBox = await breadcrumbLink.boundingBox();
      expect(breadcrumbLinkBox).not.toBeNull();
      expect(breadcrumbLinkBox!.height).toBeGreaterThanOrEqual(44);
      expect(breadcrumbLinkBox!.x + breadcrumbLinkBox!.width).toBeLessThanOrEqual(metrics.drawerRight + 2);

      const primaryDrawerAction = shell
        .locator(
          'xpath=.//button[not(ancestor::*[@data-console-pill="true"]) and not(ancestor::*[@data-console-grip="true"])]',
        )
        .filter({ hasText: /Move mooring|Log inspection|Edit/i })
        .first();
      await expect(primaryDrawerAction).toBeVisible();
      const primaryActionBox = await primaryDrawerAction.boundingBox();
      expect(primaryActionBox).not.toBeNull();
      expect(primaryActionBox!.height).toBeGreaterThanOrEqual(44);
      expect(primaryActionBox!.x + primaryActionBox!.width).toBeLessThanOrEqual(metrics.drawerRight + 2);

      await expect(grip).toBeVisible();
      const gripLeftBox = await grip.boundingBox();
      expect(gripLeftBox).not.toBeNull();
      expect(gripLeftBox!.height).toBeGreaterThanOrEqual(44);

      // Navigate to CG-2554 and verify @media print hides Console chrome, open sidebar, map canvas, and impersonation bar
      await consoleApp.gotoTown(`/console/patons/${IDS.paton1}/cg-2554`);
      await waitForChartReady(page);

      await expect(shell).toBeVisible();
      await expect(pill).toBeVisible();
      await expect(grip).toBeVisible();
      await expect(impBar).toBeVisible();
      await expect(getPrimaryChartCanvas(page)).toBeVisible();
      const aidHeading = page.getByRole("heading", { level: 2, name: "Breakwater Light A" });
      await expect(aidHeading).toBeVisible();
      await expect(page.getByText("U.S. Coast Guard Form CG-2554 Summary")).toBeVisible();

      // Open mobile sidebar before print emulation so sidebar print hiding is non-vacuous
      await page.getByRole("button", { name: "Open admin menu" }).tap();
      await expect(sidebar).toBeVisible();

      try {
        await page.emulateMedia({ media: "print" });
        await expect(aidHeading).toBeVisible();
        await expect(page.getByText("U.S. Coast Guard Form CG-2554 Summary")).toBeVisible();
        await expect(page.getByText("Core CG-2554 Station Fields")).toBeVisible();
        await expect(pill).toBeHidden();
        await expect(grip).toBeHidden();
        await expect(sidebar).toBeHidden();
        await expect(getPrimaryChartCanvas(page)).toBeHidden();
        await expect(impBar).toBeHidden();
        await expect(page.getByRole("button", { name: /Print CG-2554/i })).toBeHidden();
      } finally {
        await page.emulateMedia({ media: "screen" });
      }
    });
  });
});
