import { expect, test } from "./fixtures";
import {
  clickChartCoord,
  getConsoleLocators,
  getMapCanvasBox,
  getMooringScreenPoint,
  getPrimaryChartAttribution,
  getPrimaryChartBasemapToggle,
  getPrimaryChartControl,
  getPrimaryChartDepthLegend,
  getPrimaryChartMapLayersButton,
  getPrimaryChartRecenterAttr,
  getPrimaryChartRegion,
  getPrimaryChartZoomIn,
  getPrimaryChartZoomOut,
  hitsConsoleAt,
  measureMooringCentroid,
  readPointerCoordsAt,
  selectConsolePosition,
  touchDragPoints,
  transformPointAfterPanAndZoom,
  transformPointAfterZoomAndPan,
  waitForChartReady,
} from "./helpers";
import { IDS, MOORING_COORDS, START_VIEW, WATER_COORDS } from "./mockData";

function boxesOverlap(
  a: { x: number; y: number; width: number; height: number },
  b: { x: number; y: number; width: number; height: number },
): boolean {
  return !(
    a.x + a.width <= b.x ||
    b.x + b.width <= a.x ||
    a.y + a.height <= b.y ||
    b.y + b.height <= a.y
  );
}

test.describe("F3 Tier 1: Live Full-Viewport Chart Invariant & Chart Controls", () => {
  test("[Tier 1] F3-T1-01 Persistent full-viewport .maplibregl-canvas across / and /console/* without #map-frame-park or ChartBackdrop", async ({
    page,
    consoleApp,
  }) => {
    await consoleApp.gotoTown("/");
    await waitForChartReady(page);
    const canvasBox0 = await getMapCanvasBox(page);
    expect(canvasBox0).toEqual({ x: 0, y: 0, width: 1440, height: 900 });

    const water0 = await getMooringScreenPoint(page, WATER_COORDS.openLowerRight);
    await page.mouse.move(water0.x, water0.y);
    await page.mouse.down();
    await page.mouse.move(water0.x - 60, water0.y - 40, { steps: 10 });
    await page.waitForTimeout(60);
    await page.mouse.up();
    await page.waitForTimeout(200);

    const pt115Base = await getMooringScreenPoint(page, MOORING_COORDS[IDS.mooring115]);
    const pt115Est = { x: pt115Base.x - 60, y: pt115Base.y - 40 };
    const beforeCentroid = await measureMooringCentroid(page, {
      centerX: pt115Est.x,
      centerY: pt115Est.y,
      radiusPx: 24,
      kind: "assigned",
    });
    expect(beforeCentroid.pixelCount).toBeGreaterThanOrEqual(10);

    const checkNoParkOrBackdrop = async () => {
      expect(await page.locator('[data-testid="map-frame-park"] .maplibregl-canvas').count()).toBe(0);
      expect(await page.locator('[data-testid="tideline-chart-backdrop"]').count()).toBe(0);
      expect(await page.locator('[data-chart-backdrop-wrapper="1"]').count()).toBe(0);
      expect(await getMapCanvasBox(page)).toEqual({ x: 0, y: 0, width: 1440, height: 900 });
    };

    await checkNoParkOrBackdrop();
    await selectConsolePosition(page, "Half down");
    await page.locator("aside#admin-sidebar").getByRole("link", { name: "Moorings", exact: true }).click();
    await expect(page).toHaveURL(/\/provincetown\/console\/moorings$/);
    await checkNoParkOrBackdrop();

    await page.getByRole("link", { name: "M-114" }).first().click();
    await expect(page).toHaveURL(new RegExp(`/provincetown/console/moorings/${IDS.mooring114}(?:$|\\?)`));
    await checkNoParkOrBackdrop();

    await selectConsolePosition(page, "Retracted");
    await checkNoParkOrBackdrop();

    const afterCentroid = await measureMooringCentroid(page, {
      centerX: beforeCentroid.x,
      centerY: beforeCentroid.y,
      radiusPx: 20,
      kind: "assigned",
    });
    expect(Math.hypot(afterCentroid.x - beforeCentroid.x, afterCentroid.y - beforeCentroid.y)).toBeLessThanOrEqual(0.5);
  });

  test("[Tier 1] F3-T1-02 Desktop 1440x900 exact screen-coordinate stability after pan & zoom across all 5 Console positions (AC #1)", async ({
    page,
    consoleApp,
  }) => {
    await consoleApp.gotoTown("/");
    await waitForChartReady(page);
    const canvasBox = await getMapCanvasBox(page);
    const mapRegion = getPrimaryChartRegion(page).first();
    const initialRegionBox = await mapRegion.boundingBox();
    expect(initialRegionBox).not.toBeNull();

    const water = await getMooringScreenPoint(page, WATER_COORDS.openLowerRight);
    const panDx = -70;
    const panDy = -45;
    await page.mouse.move(water.x, water.y);
    await page.mouse.down();
    await page.mouse.move(water.x + panDx, water.y + panDy, { steps: 10 });
    await page.waitForTimeout(60);
    await page.mouse.up();

    await getPrimaryChartZoomIn(page).click();
    await page.waitForTimeout(550);

    const pt115Start = await getMooringScreenPoint(page, MOORING_COORDS[IDS.mooring115]);
    const pt115Transformed = transformPointAfterPanAndZoom(pt115Start, canvasBox, panDx, panDy, 1);
    const baselineCentroid = await measureMooringCentroid(page, {
      centerX: pt115Transformed.x,
      centerY: pt115Transformed.y,
      radiusPx: 26,
      kind: "assigned",
    });
    expect(baselineCentroid.pixelCount).toBeGreaterThanOrEqual(10);

    const beforeCoords = await readPointerCoordsAt(page, baselineCentroid.x, baselineCentroid.y);
    expect(Math.abs(beforeCoords.lat - MOORING_COORDS[IDS.mooring115][1])).toBeLessThan(0.0008);
    expect(Math.abs(beforeCoords.lng - MOORING_COORDS[IDS.mooring115][0])).toBeLessThan(0.0008);

    const pt114Start = await getMooringScreenPoint(page, MOORING_COORDS[IDS.mooring114]);
    const pt114Transformed = transformPointAfterPanAndZoom(pt114Start, canvasBox, panDx, panDy, 1);
    const m114Centroid = await measureMooringCentroid(page, {
      centerX: pt114Transformed.x,
      centerY: pt114Transformed.y,
      radiusPx: 26,
      kind: "available",
    });
    await page.mouse.click(Math.round(m114Centroid.x), Math.round(m114Centroid.y));
    const { shell } = getConsoleLocators(page);
    await expect(shell).toHaveAttribute("data-console-position", "visor");

    const checkRectUnchanged = async () => {
      expect(await getMapCanvasBox(page)).toEqual(canvasBox);
      expect(await mapRegion.boundingBox()).toEqual(initialRegionBox);
    };

    const transitions: Array<{ label: "Visor" | "Half down" | "Full down" | "Left side" | "Retracted"; exposed: boolean }> = [
      { label: "Visor", exposed: true },
      { label: "Half down", exposed: true },
      { label: "Full down", exposed: false },
      { label: "Left side", exposed: true },
      { label: "Retracted", exposed: true },
    ];

    for (const step of transitions) {
      await selectConsolePosition(page, step.label);
      for (let slice = 0; slice < 6; slice++) {
        await page.waitForTimeout(35);
        await checkRectUnchanged();
      }
      if (step.exposed) {
        const currentCentroid = await measureMooringCentroid(page, {
          centerX: baselineCentroid.x,
          centerY: baselineCentroid.y,
          radiusPx: 20,
          kind: "assigned",
        });
        expect(
          Math.hypot(currentCentroid.x - baselineCentroid.x, currentCentroid.y - baselineCentroid.y),
        ).toBeLessThanOrEqual(0.5);
        const currentCoords = await readPointerCoordsAt(page, baselineCentroid.x, baselineCentroid.y);
        expect(currentCoords.dd).toBe(beforeCoords.dd);
      }
    }
  });

  test.describe("phone 390x844 touch coordinate stability", () => {
    test.use({ viewport: { width: 390, height: 844 }, hasTouch: true });

    test("[Tier 1] F3-T1-03 Phone 390x844 exact screen-coordinate stability after zoom & touch pan across all 5 positions (AC #1)", async ({
      page,
      consoleApp,
    }) => {
      await consoleApp.gotoTown("/");
      await waitForChartReady(page);
      const canvasBox = await getMapCanvasBox(page);
      expect(canvasBox).toEqual({ x: 0, y: 0, width: 390, height: 844 });

      await getPrimaryChartZoomIn(page).tap();
      await page.waitForTimeout(550);

      await touchDragPoints(page, { x: 280, y: 560 }, { x: 155, y: 540 }, { steps: 10 });
      await page.waitForTimeout(250);

      const pt115Start = await getMooringScreenPoint(page, MOORING_COORDS[IDS.mooring115]);
      const pt115Expected = transformPointAfterZoomAndPan(pt115Start, canvasBox, 1, -125, -20);
      const baseline115 = await measureMooringCentroid(page, {
        centerX: pt115Expected.x,
        centerY: pt115Expected.y,
        radiusPx: 28,
        kind: "assigned",
      });
      expect(baseline115.pixelCount).toBeGreaterThanOrEqual(10);
      expect(baseline115.x).toBeGreaterThan(312);

      const pt114Start = await getMooringScreenPoint(page, MOORING_COORDS[IDS.mooring114]);
      const pt114Expected = transformPointAfterZoomAndPan(pt114Start, canvasBox, 1, -125, -20);
      const centroid114 = await measureMooringCentroid(page, {
        centerX: pt114Expected.x,
        centerY: pt114Expected.y,
        radiusPx: 28,
        kind: "available",
      });
      await page.touchscreen.tap(centroid114.x, centroid114.y);

      const { shell } = getConsoleLocators(page);
      await expect(shell).toHaveAttribute("data-console-position", "visor");

      for (const label of ["Visor", "Half down", "Full down", "Left side", "Retracted"] as const) {
        await selectConsolePosition(page, label);
        for (let slice = 0; slice < 5; slice++) {
          await page.waitForTimeout(35);
          expect(await getMapCanvasBox(page)).toEqual(canvasBox);
        }
        if (label !== "Full down") {
          const check = await measureMooringCentroid(page, {
            centerX: baseline115.x,
            centerY: baseline115.y,
            radiusPx: 20,
            kind: "assigned",
          });
          expect(Math.hypot(check.x - baseline115.x, check.y - baseline115.y)).toBeLessThanOrEqual(0.5);
        }
      }
    });
  });

  test("[Tier 1] F3-T1-04 Console covers M-118/M-119 while dragging exposed water pans the chart", async ({
    page,
    consoleApp,
  }) => {
    await consoleApp.gotoTown("/");
    await waitForChartReady(page);

    const pt119 = await getMooringScreenPoint(page, MOORING_COORDS[IDS.mooring119]);
    const pt118 = await getMooringScreenPoint(page, MOORING_COORDS[IDS.mooring118]);
    const water = await getMooringScreenPoint(page, WATER_COORDS.openLowerRight);

    expect(await hitsConsoleAt(page, pt119.x, pt119.y)).toBe(false);

    await clickChartCoord(page, MOORING_COORDS[IDS.mooring114]);
    await expect(getConsoleLocators(page).shell).toHaveAttribute("data-console-position", "visor");
    await expect.poll(() => hitsConsoleAt(page, pt119.x, pt119.y)).toBe(true);

    const beforeWaterCoords = await readPointerCoordsAt(page, water.x, water.y);
    await page.mouse.move(pt119.x, pt119.y);
    await page.mouse.down();
    await page.mouse.move(pt119.x - 60, pt119.y, { steps: 6 });
    await page.mouse.up();
    const afterCoveredDragCoords = await readPointerCoordsAt(page, water.x, water.y);
    expect(afterCoveredDragCoords.dd).toBe(beforeWaterCoords.dd);

    await page.mouse.move(water.x, water.y);
    await page.mouse.down();
    await page.mouse.move(water.x - 80, water.y - 40, { steps: 10 });
    await page.waitForTimeout(60);
    await page.mouse.up();
    const afterExposedVisorPan = await readPointerCoordsAt(page, water.x, water.y);
    expect(afterExposedVisorPan.dd).not.toBe(beforeWaterCoords.dd);

    await selectConsolePosition(page, "Left side");
    await expect.poll(() => hitsConsoleAt(page, pt118.x, pt118.y)).toBe(true);
    await page.mouse.move(water.x, water.y);
    await page.mouse.down();
    await page.mouse.move(water.x - 50, water.y - 40, { steps: 10 });
    await page.waitForTimeout(60);
    await page.mouse.up();
    const afterLeftPan = await readPointerCoordsAt(page, water.x, water.y);
    expect(afterLeftPan.dd).not.toBe(afterExposedVisorPan.dd);
  });

  test("[Tier 1] F3-T1-05 Chart zoom (+/-) and Recenter return camera to StartView", async ({
    page,
    consoleApp,
  }) => {
    await consoleApp.gotoTown("/");
    await waitForChartReady(page);
    const pt114Start = await getMooringScreenPoint(page, MOORING_COORDS[IDS.mooring114]);
    const water = await getMooringScreenPoint(page, WATER_COORDS.openLowerRight);

    await page.mouse.move(water.x, water.y);
    await page.mouse.down();
    await page.mouse.move(water.x - 150, water.y - 90, { steps: 10 });
    await page.waitForTimeout(60);
    await page.mouse.up();

    await getPrimaryChartZoomIn(page).click();
    await page.waitForTimeout(350);
    await getPrimaryChartZoomIn(page).click();
    await page.waitForTimeout(350);
    await getPrimaryChartZoomOut(page).click();
    await page.waitForTimeout(400);

    const btn3d = getPrimaryChartControl(page, "pk-3d-btn");
    await btn3d.click();
    await page.waitForTimeout(300);

    const shiftedCenter = await readPointerCoordsAt(page, 720, 450);
    expect(
      Math.hypot(shiftedCenter.lat - START_VIEW.centerLat, shiftedCenter.lng - START_VIEW.centerLng),
    ).toBeGreaterThan(0.0005);

    const { recenterButton } = getConsoleLocators(page);
    await expect(recenterButton).toBeVisible();
    await expect(getPrimaryChartRecenterAttr(page)).toBeVisible();
    await recenterButton.click();
    await page.waitForTimeout(650);

    const recenteredCenter = await readPointerCoordsAt(page, 720, 450);
    expect(Math.abs(recenteredCenter.lat - START_VIEW.centerLat)).toBeLessThan(0.0003);
    expect(Math.abs(recenteredCenter.lng - START_VIEW.centerLng)).toBeLessThan(0.0003);

    const pt114After = await measureMooringCentroid(page, {
      centerX: pt114Start.x,
      centerY: pt114Start.y,
      radiusPx: 22,
      kind: "available",
    });
    expect(pt114After.pixelCount).toBeGreaterThanOrEqual(10);
    expect(Math.hypot(pt114After.x - pt114Start.x, pt114After.y - pt114Start.y)).toBeLessThanOrEqual(2.5);
    await expect(btn3d).toHaveAttribute("aria-label", /Switch to 3D view/i);
  });

  test("[Tier 1] F3-T1-06 Full down hides all chart controls until exposed again while preserving OSM attribution", async ({
    page,
    consoleApp,
  }) => {
    consoleApp.state.mapSettings.hasDepthSurvey = true;
    await consoleApp.gotoTown("/");
    await waitForChartReady(page);

    const water = await getMooringScreenPoint(page, WATER_COORDS.openLowerRight);
    await page.mouse.move(water.x, water.y, { steps: 3 });

    const { shell, recenterButton } = getConsoleLocators(page);
    const zoomIn = getPrimaryChartZoomIn(page);
    const zoomOut = getPrimaryChartZoomOut(page);
    const btn3d = getPrimaryChartControl(page, "pk-3d-btn");
    const baseMap = getPrimaryChartBasemapToggle(page);
    const mapLayers = getPrimaryChartMapLayersButton(page);
    const depthReadout = getPrimaryChartControl(page, "depth-readout");
    const depthLegend = getPrimaryChartDepthLegend(page);

    for (const ctrl of [zoomIn, zoomOut, recenterButton, btn3d, baseMap, mapLayers, depthReadout, depthLegend]) {
      await expect(ctrl).toBeVisible();
    }

    await selectConsolePosition(page, "Full down");
    await expect(shell).toHaveAttribute("data-console-full", "true");

    for (const ctrl of [zoomIn, zoomOut, recenterButton, btn3d, baseMap, mapLayers, depthReadout, depthLegend]) {
      await expect(ctrl).toBeHidden();
    }
    await expect(getPrimaryChartAttribution(page)).toBeAttached();

    await selectConsolePosition(page, "Half down");
    const fullAttrAfter = await shell.getAttribute("data-console-full");
    expect(fullAttrAfter === null || fullAttrAfter === "false" || fullAttrAfter === "").toBe(true);
    for (const ctrl of [zoomIn, zoomOut, recenterButton, btn3d, baseMap, mapLayers, depthLegend]) {
      await expect(ctrl).toBeVisible();
    }
  });
});

test.describe("F3 Tier 2: Deep-Link, Multi-Route, Reduced-Motion Recenter & Non-Collision", () => {
  test("[Tier 2] F3-T2-01 Deep-linking to /provincetown/console/moorings/:id mounts live full-viewport chart without parking or ChartBackdrop", async ({
    page,
    consoleApp,
  }) => {
    await consoleApp.gotoTown(`/console/moorings/${IDS.mooring114}`);
    await waitForChartReady(page);

    expect(await page.locator('[data-testid="map-frame-park"] .maplibregl-canvas').count()).toBe(0);
    expect(await page.locator('[data-testid="tideline-chart-backdrop"]').count()).toBe(0);
    expect(await getMapCanvasBox(page)).toEqual({ x: 0, y: 0, width: 1440, height: 900 });

    const { shell } = getConsoleLocators(page);
    await expect(shell).toHaveAttribute("data-console-position", "half");
    await selectConsolePosition(page, "Visor");

    const pt115 = await getMooringScreenPoint(page, MOORING_COORDS[IDS.mooring115]);
    const c115 = await measureMooringCentroid(page, { centerX: pt115.x, centerY: pt115.y, kind: "assigned" });
    expect(c115.pixelCount).toBeGreaterThanOrEqual(10);
    expect(Math.hypot(c115.x - pt115.x, c115.y - pt115.y)).toBeLessThanOrEqual(2.5);
  });

  test("[Tier 2] F3-T2-02 Multi-route Console navigation never resizes or resets panned and zoomed chart", async ({
    page,
    consoleApp,
  }) => {
    await consoleApp.gotoTown("/");
    await waitForChartReady(page);
    const canvasBox = await getMapCanvasBox(page);

    const water = await getMooringScreenPoint(page, WATER_COORDS.openLowerRight);
    await page.mouse.move(water.x, water.y);
    await page.mouse.down();
    await page.mouse.move(water.x - 80, water.y - 40, { steps: 10 });
    await page.waitForTimeout(60);
    await page.mouse.up();
    await getPrimaryChartZoomIn(page).click();
    await page.waitForTimeout(550);

    const pt115Start = await getMooringScreenPoint(page, MOORING_COORDS[IDS.mooring115]);
    const pt115Moved = transformPointAfterPanAndZoom(pt115Start, canvasBox, -80, -40, 1);
    const baseline = await measureMooringCentroid(page, {
      centerX: pt115Moved.x,
      centerY: pt115Moved.y,
      radiusPx: 26,
      kind: "assigned",
    });

    await selectConsolePosition(page, "Half down");
    const sidebar = page.locator("aside#admin-sidebar");
    for (const label of ["Moorings", "People", "Permits & applications"] as const) {
      await sidebar.getByRole("link", { name: label, exact: true }).click();
      await page.waitForTimeout(150);
      expect(await getMapCanvasBox(page)).toEqual(canvasBox);
      const check = await measureMooringCentroid(page, {
        centerX: baseline.x,
        centerY: baseline.y,
        radiusPx: 20,
        kind: "assigned",
      });
      expect(Math.hypot(check.x - baseline.x, check.y - baseline.y)).toBeLessThanOrEqual(0.5);
    }

    await selectConsolePosition(page, "Retracted");
    const finalCheck = await measureMooringCentroid(page, {
      centerX: baseline.x,
      centerY: baseline.y,
      radiusPx: 20,
      kind: "assigned",
    });
    expect(Math.hypot(finalCheck.x - baseline.x, finalCheck.y - baseline.y)).toBeLessThanOrEqual(0.5);
  });

  test.describe("reduced motion Recenter while Console is open", () => {
    test.use({ reducedMotion: "reduce" });

    test("[Tier 2] F3-T2-03 Recenter under prefers-reduced-motion snaps back while keeping Half down and M-114 selected", async ({
      page,
      consoleApp,
    }) => {
      await consoleApp.gotoTown("/");
      await waitForChartReady(page);
      await clickChartCoord(page, MOORING_COORDS[IDS.mooring114]);
      await selectConsolePosition(page, "Half down");

      const water = await getMooringScreenPoint(page, WATER_COORDS.openLowerRight);
      await page.mouse.move(water.x, water.y);
      await page.mouse.down();
      await page.mouse.move(water.x - 140, water.y - 60, { steps: 10 });
      await page.waitForTimeout(60);
      await page.mouse.up();
      await getPrimaryChartZoomIn(page).click();
      await page.waitForTimeout(200);

      const { shell, recenterButton } = getConsoleLocators(page);
      await recenterButton.click();
      await page.waitForTimeout(150);

      await expect(shell).toHaveAttribute("data-console-position", "half");
      await expect(shell).toContainText("M-114");
      const recentered = await readPointerCoordsAt(page, 851, 562);
      expect(Math.abs(recentered.lat - WATER_COORDS.openLowerRight[1])).toBeLessThan(0.0004);
      expect(Math.abs(recentered.lng - WATER_COORDS.openLowerRight[0])).toBeLessThan(0.0004);
    });
  });

  test("[Tier 2] F3-T2-04 Open BaseMap menu and Map layers panel hide cleanly on entering Full down", async ({
    page,
    consoleApp,
  }) => {
    await consoleApp.gotoTown("/");
    await waitForChartReady(page);
    await selectConsolePosition(page, "Half down");

    const baseMapBtn = getPrimaryChartBasemapToggle(page);
    await baseMapBtn.click();
    const baseMapMenu = getPrimaryChartControl(page, "map-basemap-menu");
    await expect(baseMapMenu).toBeVisible();

    const mapLayersBtn = getPrimaryChartMapLayersButton(page);
    await expect(mapLayersBtn).toBeVisible();
    await selectConsolePosition(page, "Full down");
    await expect(baseMapBtn).toBeHidden();
    await expect(baseMapMenu).toBeHidden();
    await expect(mapLayersBtn).toBeHidden();

    await selectConsolePosition(page, "Half down");
    await expect(baseMapBtn).toBeVisible();
    await expect(mapLayersBtn).toBeVisible();
  });

  test("[Tier 2] F3-T2-05 Non-collision of Map layers, DepthReadout, and FeedbackButton with Console pill and grip at 1440x900 and 390x844", async ({
    page,
    consoleApp,
  }) => {
    consoleApp.state.mapSettings.hasDepthSurvey = true;

    for (const vp of [
      { width: 1440, height: 900 },
      { width: 390, height: 844 },
    ]) {
      await page.setViewportSize(vp);
      await consoleApp.gotoTown("/");
      await waitForChartReady(page);

      const water = await getMooringScreenPoint(page, WATER_COORDS.openLowerRight);
      await page.mouse.move(water.x, water.y, { steps: 3 });

      const { pill, grip } = getConsoleLocators(page);
      await expect(pill).toBeVisible();
      await expect(grip).toBeVisible();
      const pillBox = await pill.boundingBox();
      const gripBox = await grip.boundingBox();
      const topRightCtrlBox = await getPrimaryChartControl(page, "maplibregl-ctrl-top-right").boundingBox();
      const readoutBox = await getPrimaryChartControl(page, "depth-readout").boundingBox();
      const bottomRightControls = getPrimaryChartControl(page, "maplibregl-ctrl-bottom-right").locator(":scope > .maplibregl-ctrl");
      const feedbackBox = await page.locator('button[data-feedback-button="true"]').boundingBox();

      expect(pillBox).not.toBeNull();
      expect(gripBox).not.toBeNull();
      expect(readoutBox).not.toBeNull();
      expect(feedbackBox).not.toBeNull();

      expect(boxesOverlap(pillBox!, readoutBox!)).toBe(false);
      expect(boxesOverlap(gripBox!, readoutBox!)).toBe(false);
      if (topRightCtrlBox && topRightCtrlBox.width > 0 && topRightCtrlBox.height > 0) {
        expect(boxesOverlap(pillBox!, topRightCtrlBox)).toBe(false);
        expect(boxesOverlap(gripBox!, topRightCtrlBox)).toBe(false);
      }
      if (vp.width === 390) {
        expect(boxesOverlap(feedbackBox!, readoutBox!)).toBe(false);
        const ctrlCount = await bottomRightControls.count();
        expect(ctrlCount).toBeGreaterThan(0);
        for (let i = 0; i < ctrlCount; i++) {
          const ctrlBox = await bottomRightControls.nth(i).boundingBox();
          if (ctrlBox && ctrlBox.width > 0 && ctrlBox.height > 0) {
            expect(boxesOverlap(feedbackBox!, ctrlBox)).toBe(false);
          }
        }
      }
    }
  });

  test("[Tier 2] F3-T2-06 Cycling 3D view + pan + all 5 Console positions preserves canvas size and pointer-coords", async ({
    page,
    consoleApp,
  }) => {
    await consoleApp.gotoTown("/");
    await waitForChartReady(page);
    const canvasBox = await getMapCanvasBox(page);

    await getPrimaryChartControl(page, "pk-3d-btn").click();
    await page.waitForTimeout(350);

    const water = await getMooringScreenPoint(page, WATER_COORDS.openLowerRight);
    await page.mouse.move(water.x, water.y);
    await page.mouse.down();
    await page.mouse.move(water.x - 50, water.y - 30, { steps: 10 });
    await page.waitForTimeout(60);
    await page.mouse.up();
    await page.waitForTimeout(200);

    const pt114 = await getMooringScreenPoint(page, MOORING_COORDS[IDS.mooring114]);
    const c114 = await measureMooringCentroid(page, {
      centerX: pt114.x - 50,
      centerY: pt114.y - 30,
      radiusPx: 40,
      kind: "available",
    });
    await page.mouse.click(Math.round(c114.x), Math.round(c114.y));
    await expect(getConsoleLocators(page).shell).toHaveAttribute("data-console-position", "visor");

    const beforeCoords = await readPointerCoordsAt(page, 851, 562);

    for (const label of ["Visor", "Half down", "Full down", "Left side", "Retracted"] as const) {
      await selectConsolePosition(page, label);
      expect(await getMapCanvasBox(page)).toEqual(canvasBox);
    }

    const afterCoords = await readPointerCoordsAt(page, 851, 562);
    expect(afterCoords.dd).toBe(beforeCoords.dd);
  });
});
