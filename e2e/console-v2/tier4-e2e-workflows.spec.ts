import type { Locator, Page } from "@playwright/test";
import { expect, test } from "./fixtures";
import {
  clickChartCoord,
  getBreadcrumb,
  getConsoleLocators,
  getMapCanvasBox,
  getMooringScreenPoint,
  getPositionControl,
  getPrimaryChartAttribution,
  getPrimaryChartBasemapToggle,
  getPrimaryChartCanvas,
  getPrimaryChartControl,
  getPrimaryChartMapLayersButton,
  getPrimaryChartMarker,
  getPrimaryChartRecenterAttr,
  getPrimaryChartZoomIn,
  getPrimaryChartZoomOut,
  hitsConsoleAt,
  measureMooringCentroid,
  openPositionChooser,
  probeConsoleGeometry,
  readPointerCoordsAt,
  releaseTouchDrag,
  selectConsolePosition,
  touchDragGrip,
  waitForChartReady,
} from "./helpers";
import { IDS, MOORING_COORDS, WATER_COORDS } from "./mockData";

async function focusByKeyboard(page: Page, target: Locator): Promise<void> {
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

async function assertMagentaFocusRing(target: Locator, label: string): Promise<void> {
  await expect(target, `${label} must be focused via keyboard`).toBeFocused();
  const ring = await target.evaluate((el) => {
    const cs = getComputedStyle(el);
    return {
      focusVisible: el.matches(":focus-visible"),
      outlineColor: cs.outlineColor,
      outlineWidth: parseFloat(cs.outlineWidth),
      outlineStyle: cs.outlineStyle,
      boxShadow: cs.boxShadow,
    };
  });
  expect(ring.focusVisible, `${label} must match :focus-visible`).toBe(true);
  const hasOutlineRing =
    ring.outlineStyle !== "none" && ring.outlineWidth >= 2 && ring.outlineColor === "rgb(200, 25, 124)";
  const hasShadowRing = ring.boxShadow.includes("rgb(200, 25, 124)");
  expect(
    hasOutlineRing || hasShadowRing,
    `${label} expected #C8197C focus ring, got ${JSON.stringify(ring)}`,
  ).toBe(true);
}

test.describe("Tier 4: Real-World End-to-End Workflows (AC #1-#6)", () => {
  test("[Tier 4] T4-01 Morning harbor patrol and mooring relocation with hazard preview, 422 recovery, PUT 204, and Recenter", async ({
    page,
    consoleApp,
  }) => {
    test.setTimeout(90_000);
    consoleApp.allowExpectedHttpError(422, "/admin/moorings/");

    let failOnce = true;
    await page.route(`**/api/v1/admin/moorings/${IDS.mooring114}`, async (route) => {
      if (route.request().method() === "PUT" && failOnce) {
        failOnce = false;
        await route.fulfill({
          status: 422,
          contentType: "application/json",
          body: JSON.stringify({
            message: "That location isn't allowed — move the pin to valid water.",
            field: "geom",
          }),
        });
        return;
      }
      await route.fallback();
    });

    await consoleApp.gotoTown("/");
    await waitForChartReady(page);

    const canvasBox = await getMapCanvasBox(page);
    expect(canvasBox).toEqual({ x: 0, y: 0, width: 1440, height: 900 });

    const { shell, pill, grip, placementBar, recenterButton } = getConsoleLocators(page);
    await expect(shell).toHaveAttribute("data-console-position", "retracted");
    await expect(pill).toBeVisible();
    await expect(grip).toContainText("Console");

    const pt115Start = await getMooringScreenPoint(page, MOORING_COORDS[IDS.mooring115]);
    const baseline115 = await measureMooringCentroid(page, {
      centerX: pt115Start.x,
      centerY: pt115Start.y,
      radiusPx: 22,
      kind: "assigned",
    });
    expect(baseline115.pixelCount).toBeGreaterThanOrEqual(10);

    // Select M-114 on chart -> opens Visor without shifting M-115
    const mooringLoaded = page.waitForResponse(
      (res) => res.url().includes(`/admin/moorings/${IDS.mooring114}`) && res.request().method() === "GET",
    );
    await clickChartCoord(page, MOORING_COORDS[IDS.mooring114]);
    await mooringLoaded;

    await expect(shell).toHaveAttribute("data-console-position", "visor");
    await expect(page).toHaveURL(new RegExp(`/provincetown/console/moorings/${IDS.mooring114}$`));
    await expect(getBreadcrumb(page)).toContainText(/Moorings\s*›\s*M-114/);
    expect(await getPrimaryChartControl(page, "maplibregl-popup").count()).toBe(0);
    expect(await getMapCanvasBox(page)).toEqual(canvasBox);

    const afterVisor115 = await measureMooringCentroid(page, {
      centerX: baseline115.x,
      centerY: baseline115.y,
      radiusPx: 20,
      kind: "assigned",
    });
    expect(afterVisor115.pixelCount).toBeGreaterThanOrEqual(10);
    expect(Math.hypot(afterVisor115.x - baseline115.x, afterVisor115.y - baseline115.y)).toBeLessThanOrEqual(0.5);

    // Start Move mooring (expand to Half down if compact Visor omits the button)
    const moveBtn = page.getByRole("button", { name: "Move mooring" });
    if (!(await moveBtn.isVisible())) {
      await selectConsolePosition(page, "Half down");
    }
    await expect(moveBtn).toBeVisible();
    await moveBtn.click();

    // Hazard preview (too_close_to_mooring) disables Confirm
    const hazardVal = page.waitForResponse(
      (res) => res.url().includes("/moorings/validate") && res.request().method() === "POST",
    );
    await clickChartCoord(page, WATER_COORDS.tooCloseToM115);
    await hazardVal;
    await expect(placementBar).toBeVisible();
    await expect(placementBar).toContainText(/Too close to another mooring/i);
    const confirmBtn = placementBar.getByRole("button", { name: "Confirm" });
    await expect(confirmBtn).toBeDisabled();

    // Valid move spot enables Confirm and mounts marker
    const validVal = page.waitForResponse(
      (res) => res.url().includes("/moorings/validate") && res.request().method() === "POST",
    );
    await clickChartCoord(page, WATER_COORDS.validMoveSpot);
    await validVal;
    await expect(placementBar).toContainText("42.04711");
    await expect(placementBar).toContainText("-70.18586");
    await expect(placementBar).toContainText(/Valid/i);
    await expect(confirmBtn).toBeEnabled();

    const marker = getPrimaryChartMarker(page);
    await expect(marker).toHaveCount(1);
    await expect(marker).toBeVisible();
    const initialMarkerBox = await marker.boundingBox();
    expect(initialMarkerBox).not.toBeNull();

    // Cycle Left side -> Half down keeping proposed coordinates, marker pixels, and M-115 centroid fixed
    for (const pos of ["Left side", "Half down"] as const) {
      await selectConsolePosition(page, pos);
      await expect(placementBar).toBeVisible();
      await expect(placementBar).toContainText("42.04711");
      await expect(placementBar).toContainText("-70.18586");
      await expect(marker).toBeVisible();
      const curMarkerBox = await marker.boundingBox();
      expect(curMarkerBox).not.toBeNull();
      expect(Math.abs(curMarkerBox!.x - initialMarkerBox!.x)).toBeLessThanOrEqual(1);
      expect(Math.abs(curMarkerBox!.y - initialMarkerBox!.y)).toBeLessThanOrEqual(1);
      expect(await getMapCanvasBox(page)).toEqual(canvasBox);

      const stable115 = await measureMooringCentroid(page, {
        centerX: baseline115.x,
        centerY: baseline115.y,
        radiusPx: 20,
        kind: "assigned",
      });
      expect(stable115.pixelCount).toBeGreaterThanOrEqual(10);
      expect(Math.hypot(stable115.x - baseline115.x, stable115.y - baseline115.y)).toBeLessThanOrEqual(0.5);
    }

    // First Confirm triggers recoverable 422
    const firstPut = page.waitForResponse(
      (res) => res.url().includes(`/admin/moorings/${IDS.mooring114}`) && res.request().method() === "PUT",
    );
    await confirmBtn.click();
    expect((await firstPut).status()).toBe(422);
    await expect(page.getByText(/That location isn't allowed/i).first()).toBeVisible();
    await expect(placementBar).toBeVisible();
    await expect(placementBar).toContainText("42.04711");
    await expect(marker).toHaveCount(1);

    // Retry Confirm -> HTTP 204
    let targetCoord: readonly [number, number] = WATER_COORDS.validMoveSpot;
    let targetLatStr = "42.04711";
    let targetLngStr = "-70.18586";
    if (await confirmBtn.isDisabled()) {
      const retryVal = page.waitForResponse(
        (res) => res.url().includes("/moorings/validate") && res.request().method() === "POST",
      );
      await clickChartCoord(page, WATER_COORDS.openLowerRight);
      await retryVal;
      await expect(confirmBtn).toBeEnabled();
      targetCoord = WATER_COORDS.openLowerRight;
      targetLatStr = "42.04698";
      targetLngStr = "-70.18252";
    }

    const secondPut = page.waitForResponse(
      (res) => res.url().includes(`/admin/moorings/${IDS.mooring114}`) && res.request().method() === "PUT",
    );
    await confirmBtn.click();
    expect((await secondPut).status()).toBe(204);
    await expect(placementBar).toBeHidden();
    await expect(marker).toHaveCount(0);
    await expect(shell).toContainText(targetLatStr);
    await expect(shell).toContainText(targetLngStr);

    const updatedM114 = consoleApp.state.moorings.find((m) => m.id === IDS.mooring114);
    expect(updatedM114).toBeDefined();
    expect(Math.abs(updatedM114!.geom.coordinates[0] - targetCoord[0])).toBeLessThan(0.0002);
    expect(Math.abs(updatedM114!.geom.coordinates[1] - targetCoord[1])).toBeLessThan(0.0002);

    // Pan strictly in exposed lower-right water below Half down + ZoomIn, then Recenter
    const openPt = await getMooringScreenPoint(page, WATER_COORDS.openLowerRight);
    await page.mouse.move(960, 700);
    await page.mouse.down();
    await page.mouse.move(820, 620, { steps: 10 });
    await page.waitForTimeout(60);
    await page.mouse.up();
    await page.waitForTimeout(150);
    await getPrimaryChartZoomIn(page).click();
    await page.waitForTimeout(450);

    const shiftedWater = await readPointerCoordsAt(page, openPt.x, openPt.y);
    expect(
      Math.hypot(shiftedWater.lat - WATER_COORDS.openLowerRight[1], shiftedWater.lng - WATER_COORDS.openLowerRight[0]),
    ).toBeGreaterThan(0.0005);

    await expect(getPrimaryChartRecenterAttr(page)).toBeVisible();
    await recenterButton.click();
    await page.waitForTimeout(650);

    const recenteredWater = await readPointerCoordsAt(page, openPt.x, openPt.y);
    expect(Math.abs(recenteredWater.lat - WATER_COORDS.openLowerRight[1])).toBeLessThan(0.0003);
    expect(Math.abs(recenteredWater.lng - WATER_COORDS.openLowerRight[0])).toBeLessThan(0.0003);

    const movedPt = await getMooringScreenPoint(page, targetCoord);
    await expect
      .poll(
        async () => {
          const c = await measureMooringCentroid(page, {
            centerX: movedPt.x,
            centerY: movedPt.y,
            radiusPx: 14,
            kind: "available",
          });
          return c.pixelCount >= 10 && Math.hypot(c.x - movedPt.x, c.y - movedPt.y) <= 2.5;
        },
        { timeout: 5_000 },
      )
      .toBe(true);

    await expect(shell).toHaveAttribute("data-console-position", "half");
    await expect(shell).toContainText("M-114");
    await expect(shell).toContainText(targetLatStr);
    await expect(shell).toContainText(targetLngStr);
  });

  test("[Tier 4] T4-02 Application intake, live-chart placement, Left side review, permit approval, and breadcrumb return", async ({
    page,
    consoleApp,
  }) => {
    test.setTimeout(90_000);

    await consoleApp.gotoTown("/");
    await waitForChartReady(page);
    await selectConsolePosition(page, "Half down");

    const { shell, placementBar } = getConsoleLocators(page);
    await expect(shell).toHaveAttribute("data-console-position", "half");

    // Inspect NotificationBell action item and close with Esc without retracting Console
    await page.getByRole("button", { name: "Notifications, 1 to do" }).click();
    const bellRegion = page.getByRole("region", { name: "Harbor action items" });
    await expect(bellRegion).toBeVisible();
    await expect(bellRegion).toContainText("Review mooring application 2026-0041");
    await expect(bellRegion).toContainText("Sam Skipper");
    await page.keyboard.press("Escape");
    await expect(bellRegion).toBeHidden();
    await expect(shell).toHaveAttribute("data-console-position", "half");

    // Navigate via sidebar Permits & applications -> 2026-0041
    await page.locator("aside#admin-sidebar").getByRole("link", { name: "Permits & applications", exact: true }).click();
    await expect(page).toHaveURL(/\/provincetown\/console\/permits\?tab=permits/);
    await page.getByRole("link", { name: /2026-0041/i }).first().click();
    await expect(page).toHaveURL(new RegExp(`/provincetown/console/applications/${IDS.appPending}(?:$|\\?)`));
    await expect(getBreadcrumb(page)).toContainText(/Permits & applications\s*›.*2026-0041/);

    const permitInput = page.getByLabel(/Permit number/i);
    const condInput = page.locator("#grant-specialConditions");
    await permitInput.fill("M-2026-041");
    await condInput.fill("Inspect storm pennant before June 15");

    // Start live-chart placement with anchored locator (never matches Approve & place mooring)
    await page
      .getByRole("button", { name: /^(Place on chart|Move pin on chart|Move on chart|Place mooring)$/i })
      .first()
      .click();

    const valPromise = page.waitForResponse(
      (res) => res.url().includes("/moorings/validate") && res.request().method() === "POST",
    );
    await clickChartCoord(page, WATER_COORDS.validMoveSpot);
    await valPromise;

    await expect(placementBar).toBeVisible();
    await expect(placementBar).toContainText("42.04711");
    await expect(placementBar).toContainText("-70.18586");
    await expect(placementBar).toContainText(/Valid/i);
    const marker = getPrimaryChartMarker(page);
    await expect(marker).toBeVisible();
    const markerHalfBox = await marker.boundingBox();
    expect(markerHalfBox).not.toBeNull();
    await expect(shell).toHaveAttribute("data-console-position", "half");

    // Move Half down -> Left side preserving placement bar and marker position
    await selectConsolePosition(page, "Left side");
    await expect(shell).toHaveAttribute("data-console-position", "left");
    await expect(placementBar).toBeVisible();
    await expect(placementBar).toContainText("42.04711");
    await expect(placementBar).toContainText("-70.18586");
    await expect(marker).toBeVisible();
    const markerLeftBox = await marker.boundingBox();
    expect(markerLeftBox).not.toBeNull();
    expect(Math.abs(markerLeftBox!.x - markerHalfBox!.x)).toBeLessThanOrEqual(1);
    expect(Math.abs(markerLeftBox!.y - markerHalfBox!.y)).toBeLessThanOrEqual(1);

    // Confirm placement (supports both direct-submit Confirm and two-step Approve & place mooring)
    const submitCapture: {
      count: number;
      endpoint: "grant" | "propose" | null;
      body: {
        point?: { coordinates?: number[] };
        permitNumber?: string;
        specialConditions?: string;
      } | null;
    } = {
      count: 0,
      endpoint: null,
      body: null,
    };
    const isSubmitUrl = (url: string) =>
      url.includes(`/admin/applications/${IDS.appPending}/grant`) ||
      url.includes(`/admin/applications/${IDS.appPending}/propose`);

    const onRequest = (req: { method(): string; url(): string; postDataJSON(): unknown }) => {
      if (req.method() === "POST" && isSubmitUrl(req.url())) {
        submitCapture.count += 1;
        submitCapture.endpoint = req.url().includes("/grant") ? "grant" : "propose";
        submitCapture.body = req.postDataJSON() as typeof submitCapture.body;
      }
    };
    page.on("request", onRequest);
    const postPromise = page.waitForResponse((res) => res.request().method() === "POST" && isSubmitUrl(res.url()));

    let postResStatus = 0;
    try {
      await placementBar.getByRole("button", { name: "Confirm" }).click();
      await Promise.race([postPromise, placementBar.waitFor({ state: "hidden" })]);
      if (submitCapture.count === 0) {
        await Promise.race([postPromise.then(() => "posted"), page.waitForTimeout(250).then(() => "idle")]);
      }
      if (submitCapture.count === 0) {
        await expect(permitInput).toHaveValue("M-2026-041");
        await expect(condInput).toHaveValue("Inspect storm pennant before June 15");
        const approveBtn = page.getByRole("button", { name: /^Approve & place mooring$/i }).first();
        await expect(approveBtn).toBeVisible();
        await approveBtn.click();
      }
      const postRes = await postPromise;
      postResStatus = postRes.status();
    } finally {
      page.off("request", onRequest);
    }

    expect(postResStatus).toBe(204);
    expect(submitCapture.count).toBe(1);
    expect(submitCapture.body?.point?.coordinates).toBeDefined();
    expect(Math.abs(submitCapture.body!.point!.coordinates![0] - WATER_COORDS.validMoveSpot[0])).toBeLessThan(0.0002);
    expect(Math.abs(submitCapture.body!.point!.coordinates![1] - WATER_COORDS.validMoveSpot[1])).toBeLessThan(0.0002);
    if (submitCapture.endpoint === "grant") {
      expect(submitCapture.body?.permitNumber).toBe("M-2026-041");
      expect(submitCapture.body?.specialConditions).toBe("Inspect storm pennant before June 15");
    }
    expect(consoleApp.state.actionItems).toHaveLength(0);
    await expect(placementBar).toBeHidden();
    await expect(shell).toContainText(/M-2026-041|Proposed|Granted/i);
    await expect(shell).toHaveAttribute("data-console-position", "left");

    // Follow top-left breadcrumb back (Left side -> Half down)
    await getBreadcrumb(page).getByRole("link", { name: "Permits & applications", exact: true }).click();
    await expect(page).toHaveURL(/\/provincetown\/console\/permits(?:\?tab=(?:permits|queue))?$/);
    expect(page.url()).not.toContain("returnTo=");
    await expect(shell).toHaveAttribute("data-console-position", "half");
    await expect(page.locator("aside#admin-sidebar")).toBeVisible();
    await expect(getPrimaryChartCanvas(page)).toBeVisible();
    expect(await page.locator('[data-testid="map-frame-park"] .maplibregl-canvas').count()).toBe(0);
    expect(consoleApp.unhandledApiRequests).toEqual([]);
  });

  test("[Tier 4] T4-03 Multi-record triage with draft isolation, breadcrumbs, UniversalSearch, browser history, and clean PUT 204 save", async ({
    page,
    consoleApp,
  }) => {
    test.setTimeout(90_000);
    consoleApp.allowExpectedHttpError(422, "/admin/moorings/");

    let holdAutosave = true;
    await page.route("**/api/v1/admin/moorings/*", async (route) => {
      if (route.request().method() === "PUT" && holdAutosave) {
        await route.fulfill({
          status: 422,
          contentType: "application/json",
          body: JSON.stringify({ message: "Hold draft during triage", field: "tackle_note" }),
        });
        return;
      }
      await route.fallback();
    });

    await consoleApp.gotoTown("/");
    await waitForChartReady(page);

    const { shell } = getConsoleLocators(page);
    await expect(shell).toHaveAttribute("data-console-position", "retracted");

    // Click M-114 -> Visor -> expand to Half down and edit tackle_note
    await clickChartCoord(page, MOORING_COORDS[IDS.mooring114]);
    await expect(shell).toHaveAttribute("data-console-position", "visor");
    await expect(page).toHaveURL(new RegExp(`/provincetown/console/moorings/${IDS.mooring114}$`));
    await expect(getBreadcrumb(page)).toContainText(/Moorings\s*›\s*M-114/);

    await selectConsolePosition(page, "Half down");
    await page.getByRole("button", { name: "Edit" }).first().click();
    await expect(page.locator("#mooring-field-tackle_note")).toBeVisible();
    await page.locator("#mooring-field-tackle_note").fill("M-114 patrol draft — replace shackle");

    // Click M-115 on exposed chart -> stays Half down with real M-115 facts and zero bleed
    await clickChartCoord(page, MOORING_COORDS[IDS.mooring115]);
    await expect(shell).toHaveAttribute("data-console-position", "half");
    await expect(page).toHaveURL(new RegExp(`/provincetown/console/moorings/${IDS.mooring115}$`));
    await expect(shell).toContainText("M-115");
    await expect(shell).toContainText("Assigned");
    await expect(shell).toContainText("Set in service");
    await expect(shell).toContainText("42.04801, -70.18240");
    await expect(shell).toContainText("750 lb mushroom, inspected 2026");
    await expect(shell).not.toContainText("M-114 patrol draft");

    await page.getByRole("button", { name: "Edit" }).first().click();
    await expect(page.locator("#mooring-field-tackle_note")).toBeVisible();
    await page.locator("#mooring-field-tackle_note").fill("M-115 patrol draft — check pennant");

    // Switch to Visor -> click Moorings breadcrumb -> transitions to Half down
    await selectConsolePosition(page, "Visor");
    await expect(shell).toHaveAttribute("data-console-position", "visor");
    const bc115 = getBreadcrumb(page);
    await expect(bc115).toContainText(/Moorings\s*›\s*M-115/);
    await bc115.getByRole("link", { name: "Moorings", exact: true }).click();
    await expect(shell).toHaveAttribute("data-console-position", "half");
    await expect(page).toHaveURL(/\/provincetown\/console\/moorings$/);
    const sidebar = page.locator("aside#admin-sidebar");
    await expect(sidebar).toBeVisible();

    // Navigate to Vessels -> verify detail positions disabled on index -> open Sea Breeze
    await sidebar.getByRole("link", { name: "Vessels", exact: true }).click();
    await expect(page).toHaveURL(/\/provincetown\/console\/vessels$/);
    await openPositionChooser(page);
    await expect(getPositionControl(page, "Visor")).toBeDisabled();
    await expect(getPositionControl(page, "Left side")).toBeDisabled();
    await page.keyboard.press("Escape");

    await page.getByRole("link", { name: "Sea Breeze" }).first().click();
    await expect(page).toHaveURL(new RegExp(`/provincetown/console/vessels/${IDS.vesselSeaBreeze}(?:$|\\?)`));
    const vesselBc = getBreadcrumb(page);
    await expect(vesselBc).toContainText(/(?:Vessels|All vessels)\s*›\s*Sea Breeze/);
    await expect(vesselBc.getByRole("link").first()).toHaveAttribute("href", /\/provincetown\/console\/vessels$/);

    // UniversalSearch Cmd/Ctrl+K -> M-114
    await page.keyboard.press("ControlOrMeta+k");
    const searchDialog = page.getByRole("dialog", { name: "Universal search" });
    await expect(searchDialog).toBeVisible();
    const searchInput = searchDialog.getByRole("combobox");
    await searchInput.fill("M-114");
    await expect(
      searchDialog
        .getByRole("button", { name: /M-114/i })
        .or(searchDialog.getByRole("link", { name: /M-114/i }))
        .first(),
    ).toBeVisible();
    await searchInput.press("Enter");

    await expect(page).toHaveURL(new RegExp(`/provincetown/console/moorings/${IDS.mooring114}$`));
    await expect(page.locator("#mooring-field-tackle_note")).toHaveValue("M-114 patrol draft — replace shackle");
    expect(consoleApp.state.moorings.find((m) => m.id === IDS.mooring114)?.fieldValues.tackle_note).toBe(
      "500 lb mushroom, 3/4 in chain",
    );

    // Browser Back & Forward preserve route and unsaved M-114 draft
    await page.goBack({ waitUntil: "commit" });
    await expect(page).toHaveURL(new RegExp(`/provincetown/console/vessels/${IDS.vesselSeaBreeze}(?:$|\\?)`));
    await expect(shell).toContainText("Sea Breeze");

    await page.goForward({ waitUntil: "commit" });
    await expect(page).toHaveURL(new RegExp(`/provincetown/console/moorings/${IDS.mooring114}$`));
    await expect(page.locator("#mooring-field-tackle_note")).toHaveValue("M-114 patrol draft — replace shackle");

    // Release hold and commit M-114 draft cleanly (PUT HTTP 204)
    holdAutosave = false;
    const savePut = page.waitForResponse(
      (res) => res.url().includes(`/admin/moorings/${IDS.mooring114}`) && res.request().method() === "PUT",
    );
    await page.locator("#mooring-field-tackle_note").fill("M-114 patrol draft — verified");
    await page.getByRole("button", { name: "Done" }).first().click();
    expect((await savePut).status()).toBe(204);
    expect(consoleApp.state.moorings.find((m) => m.id === IDS.mooring114)?.fieldValues.tackle_note).toBe(
      "M-114 patrol draft — verified",
    );
    await expect(shell).toContainText("M-114 patrol draft — verified");
  });

  test.describe("T4-04: phone 390x844 dockside touch workflow", () => {
    test.use({ viewport: { width: 390, height: 844 }, hasTouch: true });

    test("[Tier 4] T4-04 Dockside mobile harbormaster touch workflow (tap M-114, Left side drawer, live-chart move, PUT 204, empty-water retract)", async ({
      page,
      consoleApp,
    }) => {
      test.setTimeout(90_000);

      await consoleApp.gotoTown("/");
      await waitForChartReady(page);
      expect(await getMapCanvasBox(page)).toEqual({ x: 0, y: 0, width: 390, height: 844 });

      const { shell, pill, grip, placementBar, selectionActions } = getConsoleLocators(page);
      await expect(shell).toHaveAttribute("data-console-position", "retracted");
      await expect(grip).toBeVisible();
      await expect(grip).toContainText("Console");

      const touchRules = await page.evaluate(() => {
        const g = document.querySelector('[data-console-grip="true"]');
        const p = document.querySelector('[data-console-pill="true"]');
        return {
          gripTouch: g ? getComputedStyle(g).touchAction : "",
          pillTouch: p ? getComputedStyle(p).touchAction : "",
          bodyTouch: getComputedStyle(document.body).touchAction,
        };
      });
      expect(touchRules.gripTouch).toBe("none");
      expect(touchRules.pillTouch).not.toBe("none");
      expect(touchRules.bodyTouch).not.toBe("none");

      const gripBox0 = await grip.boundingBox();
      expect(gripBox0).not.toBeNull();
      expect(gripBox0!.height).toBeGreaterThanOrEqual(44);

      // Tap M-114 -> Retracted -> Visor
      const pt114 = await getMooringScreenPoint(page, MOORING_COORDS[IDS.mooring114]);
      await page.touchscreen.tap(Math.round(pt114.x), Math.round(pt114.y));
      await expect(shell).toHaveAttribute("data-console-position", "visor");
      await expect(page).toHaveURL(new RegExp(`/provincetown/console/moorings/${IDS.mooring114}$`));
      await expect(shell).toContainText("M-114");

      // Touch-drag Console grip -> Left side
      await touchDragGrip(page, { x: 32, y: 320 }, { steps: 10, release: false });
      await expect(shell).toHaveAttribute("data-console-preview", "left");
      await releaseTouchDrag(page);
      await expect(shell).toHaveAttribute("data-console-position", "left");
      const previewCleared = await shell.getAttribute("data-console-preview");
      expect(previewCleared === null || previewCleared === "").toBe(true);

      // Verify readable Left side drawer, >= 60 px exposed right strip, and >= 44 px unclipped touch targets
      const leftGeo = await probeConsoleGeometry(page);
      expect(leftGeo.drawerRightPx).toBeGreaterThanOrEqual(240);
      expect(leftGeo.drawerRightPx).toBeLessThanOrEqual(328);
      expect(390 - leftGeo.drawerRightPx).toBeGreaterThanOrEqual(60);
      expect(leftGeo.pillBox).not.toBeNull();
      expect(leftGeo.pillBox!.y).toBeLessThan(80);
      expect(await hitsConsoleAt(page, 330, 488)).toBe(false);
      expect(await hitsConsoleAt(page, 326, 534)).toBe(false);
      expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);

      await expect(pill).toBeVisible();
      const gripLeftBox = await grip.boundingBox();
      expect(gripLeftBox).not.toBeNull();
      expect(gripLeftBox!.height).toBeGreaterThanOrEqual(44);

      const breadcrumbLink = getBreadcrumb(page).getByRole("link").first();
      await expect(breadcrumbLink).toBeVisible();
      const bcLinkBox = await breadcrumbLink.boundingBox();
      expect(bcLinkBox).not.toBeNull();
      expect(bcLinkBox!.height).toBeGreaterThanOrEqual(44);
      expect(bcLinkBox!.x + bcLinkBox!.width).toBeLessThanOrEqual(leftGeo.drawerRightPx + 2);

      const moveBtn = page.getByRole("button", { name: "Move mooring" });
      await expect(moveBtn).toBeVisible();
      const moveBtnBox = await moveBtn.boundingBox();
      expect(moveBtnBox).not.toBeNull();
      expect(moveBtnBox!.height).toBeGreaterThanOrEqual(44);
      expect(moveBtnBox!.x + moveBtnBox!.width).toBeLessThanOrEqual(leftGeo.drawerRightPx + 2);

      // Start Move mooring -> tap exposed right-strip openLowerRight -> switch to Visor -> tap validMoveSpot
      await moveBtn.tap();
      const openPt = await getMooringScreenPoint(page, WATER_COORDS.openLowerRight);
      const valOpen = page.waitForResponse(
        (res) => res.url().includes("/moorings/validate") && res.request().method() === "POST",
      );
      await page.touchscreen.tap(Math.round(openPt.x), Math.round(openPt.y));
      await valOpen;
      await expect(placementBar).toBeVisible();
      await expect(placementBar).toContainText("42.04698");
      await expect(shell).toHaveAttribute("data-console-position", "left");

      await selectConsolePosition(page, "Visor");
      await expect(shell).toHaveAttribute("data-console-position", "visor");
      await expect(placementBar).toBeVisible();
      await expect(placementBar).toContainText("42.04698");

      const validPt = await getMooringScreenPoint(page, WATER_COORDS.validMoveSpot);
      const valValid = page.waitForResponse(
        (res) => res.url().includes("/moorings/validate") && res.request().method() === "POST",
      );
      await page.touchscreen.tap(Math.round(validPt.x), Math.round(validPt.y));
      await valValid;
      await expect(shell).toHaveAttribute("data-console-position", "visor");
      await expect(placementBar).toContainText("42.04711");
      await expect(placementBar).toContainText("-70.18586");
      await expect(placementBar).toContainText(/Valid/i);
      await expect(getPrimaryChartMarker(page)).toBeVisible();

      // Confirm move (PUT HTTP 204)
      const putDone = page.waitForResponse(
        (res) => res.url().includes(`/admin/moorings/${IDS.mooring114}`) && res.request().method() === "PUT",
      );
      await placementBar.getByRole("button", { name: "Confirm" }).tap();
      expect((await putDone).status()).toBe(204);
      await expect(placementBar).toBeHidden();
      await expect(getPrimaryChartMarker(page)).toHaveCount(0);
      await expect(shell).toContainText("42.04711");
      await expect(shell).toContainText("-70.18586");

      // Tap empty water in Visor -> retracts cleanly
      await page.touchscreen.tap(Math.round(openPt.x), Math.round(openPt.y));
      await expect(shell).toHaveAttribute("data-console-position", "retracted");
      if ((await selectionActions.count()) > 0) {
        await expect(selectionActions).toBeHidden();
      } else {
        expect(await selectionActions.count()).toBe(0);
      }
      expect(await getMapCanvasBox(page)).toEqual({ x: 0, y: 0, width: 390, height: 844 });
      expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
    });
  });

  test.describe("T4-05: platform superuser apex-to-town multi-tenant workflow", () => {
    test.use({ persona: "super" });

    test("[Tier 4] T4-05 Platform superuser apex-to-town workflow with cross-town draft isolation and /console/harbor primary chart invariant", async ({
      page,
      consoleApp,
    }) => {
      test.setTimeout(120_000);
      consoleApp.allowExpectedHttpError(422, "/admin/moorings/");

      // Activate Truro Harbor in mock state
      consoleApp.state.authorities.push({
        geoid: "2500170675",
        name: "Truro",
        state: "MA",
        suggestedSlug: "truro-ma",
        coastal: true,
        hidden: false,
        active: true,
        authorityId: "eeeeeeee-eeee-4eee-8eee-000000000002",
        authoritySlug: "truro-ma",
        authorityName: "Truro Harbor",
        primaryColor: "#0ea5e9",
        tier: "standard",
        transactionFeeCents: 0,
        features: { chart: true, townSheet: true, messaging: true, waitlists: true, permits: true },
        researchStatus: "up_to_date",
        needsReviewCount: 0,
      });
      consoleApp.state.municipalities.push({
        id: "eeeeeeee-eeee-4eee-8eee-000000000002",
        slug: "truro-ma",
        name: "Truro Harbor",
        primaryColor: "#0ea5e9",
        logoUrl: null,
        tier: "standard",
        transactionFeeCents: 0,
        features: { chart: true, townSheet: true, messaging: true, waitlists: true, permits: true },
        createdAt: "2026-01-01T00:00:00Z",
      });
      consoleApp.state.townHidden["2500170675"] = false;

      const truroMooring = {
        ...consoleApp.state.moorings.find((m) => m.id === IDS.mooring114)!,
        label: "TR-114",
        fieldValues: { tackle_note: "Truro original tackle" },
      };

      // Exact LIFO route registration order: #1 truro-ma -> #2 search -> #3 PUT 422 hold
      await page.route("**/truro-ma/api/v1/**", async (route) => {
        const url = new URL(route.request().url());
        const path = url.pathname.replace(/^\/truro-ma\/api\/v1/, "");
        if (path === "/tenant") {
          await route.fulfill({
            status: 200,
            contentType: "application/json",
            body: JSON.stringify({
              ...consoleApp.state.tenant,
              slug: "truro-ma",
              name: "Truro Harbor",
            }),
          });
          return;
        }
        if (path === `/admin/moorings/${IDS.mooring114}` && route.request().method() === "GET") {
          await route.fulfill({
            status: 200,
            contentType: "application/json",
            body: JSON.stringify(truroMooring),
          });
          return;
        }
        if (path === "/map") {
          await route.fulfill({
            status: 200,
            contentType: "application/json",
            body: JSON.stringify({
              settings: { ...consoleApp.state.mapSettings, centerLng: -70.08, centerLat: 42.0 },
              waitlistCount: 0,
              harbors: { type: "FeatureCollection", features: [] },
              approvedWaters: null,
              restrictedAreas: { type: "FeatureCollection", features: [] },
              mooringFields: { type: "FeatureCollection", features: [] },
              moorings: {
                type: "FeatureCollection",
                features: [
                  {
                    type: "Feature",
                    geometry: truroMooring.geom,
                    properties: { id: truroMooring.id, label: truroMooring.label, status: truroMooring.status },
                  },
                ],
              },
              eelgrass: { type: "FeatureCollection", features: [] },
              mooringBlocks: { type: "FeatureCollection", features: [] },
              structures: { type: "FeatureCollection", features: [] },
              patons: { type: "FeatureCollection", features: [] },
              permitAreas: [],
            }),
          });
          return;
        }
        await route.fallback();
      });

      await page.route("**/api/v1/search*", async (route) => {
        const url = new URL(route.request().url());
        const q = (url.searchParams.get("q") ?? "").toLowerCase();
        const moorings = [
          {
            id: IDS.mooring114,
            label: "M-114",
            status: "available",
            holderName: null,
            vesselName: null,
            permitNumber: null,
            tenantSlug: "provincetown",
            tenantName: "Provincetown Harbor",
            to: `/console/moorings/${IDS.mooring114}`,
            quickAction: { id: "open", label: "Open", to: `/console/moorings/${IDS.mooring114}` },
          },
          {
            id: IDS.mooring114,
            label: "TR-114",
            status: "available",
            holderName: null,
            vesselName: null,
            permitNumber: null,
            tenantSlug: "truro-ma",
            tenantName: "Truro Harbor",
            to: `/console/moorings/${IDS.mooring114}`,
            quickAction: { id: "open", label: "Open", to: `/console/moorings/${IDS.mooring114}` },
          },
        ].filter((m) => !q || m.label.toLowerCase().includes(q));
        await route.fulfill({
          status: 200,
          contentType: "application/json",
          body: JSON.stringify({ people: [], vessels: [], moorings, slips: [], permits: [] }),
        });
      });

      await page.route("**/api/v1/admin/moorings/*", async (route) => {
        if (route.request().method() === "PUT") {
          await route.fulfill({
            status: 422,
            contentType: "application/json",
            body: JSON.stringify({ message: "Hold unsaved draft across town switch", field: "tackle_note" }),
          });
          return;
        }
        await route.fallback();
      });

      // Step 1-3: Apex /console/authorities with platform-only sidebar regions
      await consoleApp.gotoApex("/console/authorities");
      await waitForChartReady(page);

      const { shell, pill, grip, placementBar } = getConsoleLocators(page);
      await expect(shell).toHaveAttribute("data-console-position", "half");
      await expect(pill).toBeVisible();
      await expect(grip).toContainText("Console");
      expect(await page.locator('[data-testid="map-frame-park"] .maplibregl-canvas').count()).toBe(0);

      const sidebar = page.locator("aside#admin-sidebar");
      await expect(sidebar).toBeVisible();
      await expect(sidebar.getByRole("region", { name: "Platform", exact: true })).toBeVisible();
      await expect(sidebar.getByRole("region", { name: "Compliance", exact: true })).toBeVisible();
      await expect(sidebar.getByRole("region", { name: "Tracker", exact: true })).toBeVisible();
      await expect(sidebar.getByRole("region", { name: "Helm Station", exact: true })).toHaveCount(0);
      await expect(sidebar.getByRole("region", { name: "Manifest", exact: true })).toHaveCount(0);
      await expect(sidebar.getByRole("region", { name: "Engine Room", exact: true })).toHaveCount(0);

      // Step 4: Open Provincetown Harbor authority detail
      await page.getByRole("link", { name: "Provincetown Harbor" }).first().click();
      await expect(page).toHaveURL(/\/console\/authorities\/provincetown$/);
      const authBc = getBreadcrumb(page);
      await expect(authBc).toBeVisible();
      await expect(authBc).toContainText(/Authorit(?:y|ies)\s*›\s*Provincetown Harbor/);
      await expect(authBc.getByRole("link").first()).toHaveAttribute("href", /\/console\/authorities$/);
      await expect(page.getByRole("link", { name: /Open town chart/i })).toHaveAttribute("href", "/provincetown");

      // Step 5-6: Navigate to Provincetown M-114 and create both field and move drafts
      await consoleApp.gotoTown(`/console/moorings/${IDS.mooring114}`);
      await waitForChartReady(page);
      await expect(shell).toHaveAttribute("data-console-position", "half");
      await expect(shell).toContainText("M-114");
      await expect(sidebar.getByRole("region", { name: "Helm Station", exact: true })).toBeVisible();
      await expect(sidebar.getByRole("region", { name: "Platform", exact: true })).toBeVisible();

      await page.getByRole("button", { name: "Edit" }).first().click();
      await expect(page.locator("#mooring-field-tackle_note")).toBeVisible();
      await page.locator("#mooring-field-tackle_note").fill("Provincetown superuser draft 114");

      await page.getByRole("button", { name: "Move mooring" }).click();
      const valPromise = page.waitForResponse(
        (res) => res.url().includes("/moorings/validate") && res.request().method() === "POST",
      );
      await clickChartCoord(page, WATER_COORDS.validMoveSpot);
      await valPromise;
      await expect(placementBar).toBeVisible();
      await expect(placementBar).toContainText("42.04711");

      // Step 7: Switch via UniversalSearch to Truro TR-114 (same UUID) -> zero bleed
      await page.keyboard.press("ControlOrMeta+k");
      const searchDialog = page.getByRole("dialog", { name: "Universal search" });
      await expect(searchDialog).toBeVisible();
      const searchInput = searchDialog.getByRole("combobox");
      await searchInput.fill("TR-114");
      await searchDialog
        .getByRole("button", { name: /TR-114/i })
        .or(searchDialog.getByRole("link", { name: /TR-114/i }))
        .first()
        .click();

      await expect(page).toHaveURL(new RegExp(`/truro-ma/console/moorings/${IDS.mooring114}$`));
      await expect(shell).toContainText("TR-114");
      await expect(shell).toContainText("Truro original tackle");
      await expect(shell).not.toContainText("Provincetown superuser draft 114");
      await expect(placementBar).toBeHidden();

      // Step 8: Switch back via UniversalSearch to Provincetown M-114 -> both drafts preserved
      await page.keyboard.press("ControlOrMeta+k");
      await expect(searchDialog).toBeVisible();
      await searchInput.fill("M-114");
      await searchDialog
        .getByRole("button", { name: /M-114/i })
        .or(searchDialog.getByRole("link", { name: /M-114/i }))
        .first()
        .click();

      await expect(page).toHaveURL(new RegExp(`/provincetown/console/moorings/${IDS.mooring114}$`));
      await expect(shell).toContainText("M-114");
      await expect(page.locator("#mooring-field-tackle_note")).toHaveValue("Provincetown superuser draft 114");
      await expect(placementBar).toBeVisible();
      await expect(placementBar).toContainText("42.04711");
      await placementBar.getByRole("button", { name: "Cancel" }).click();
      await expect(placementBar).toBeHidden();

      // Step 9: Sidebar Harbor settings -> /console/harbor primary chart invariant (D6)
      await sidebar.getByRole("link", { name: "Harbor settings", exact: true }).click();
      await expect(page).toHaveURL(/\/provincetown\/console\/harbor$/);
      await expect(page.getByRole("heading", { level: 1, name: "Manage harbor" })).toBeVisible();
      await waitForChartReady(page);
      await expect(getPrimaryChartCanvas(page)).toHaveCount(1);
      expect(await getMapCanvasBox(page)).toEqual({ x: 0, y: 0, width: 1440, height: 900 });
      expect(await page.locator('[data-testid="map-frame-park"] .maplibregl-canvas').count()).toBe(0);
      expect(await page.locator('[data-testid="tideline-chart-backdrop"]').count()).toBe(0);

      const harborGeo = await probeConsoleGeometry(page);
      expect(harborGeo.centerBottomRatio).toBeGreaterThanOrEqual(0.44);
      expect(harborGeo.centerBottomRatio).toBeLessThanOrEqual(0.56);
    });
  });

  test.describe("T4-06: keyboard-only A11y, reduced-motion/transparency, chrome offsets, and role guards", () => {
    test.use({
      reducedMotion: "reduce",
      reducedTransparency: "reduce",
      envBanner: true,
      persona: "impersonating",
    });

    test("[Tier 4] T4-06 Keyboard-only Console navigation, #C8197C focus ring, Full down control hiding, Esc layering, zero nested forms, and role/permission isolation", async ({
      page,
      consoleApp,
    }) => {
      test.setTimeout(120_000);
      consoleApp.state.mapSettings.hasDepthSurvey = true;

      await consoleApp.gotoTown("/");
      await waitForChartReady(page);

      const { shell, pill, grip, recenterButton } = getConsoleLocators(page);
      const banner = page.locator('body > div[role="note"]');
      const impBar = page.getByRole("region", { name: "Impersonation status" });
      await expect(banner).toBeVisible();
      await expect(banner).toContainText("STAGING");
      await expect(impBar).toBeVisible();
      await expect(page.getByRole("button", { name: "Return to my account" })).toBeVisible();
      await expect(shell).toHaveAttribute("data-console-position", "retracted");
      await expect(pill).toBeVisible();
      await expect(grip).toBeVisible();

      const bannerBox = await banner.boundingBox();
      const impBox = await impBar.boundingBox();
      const pillBox = await pill.boundingBox();
      expect(bannerBox).not.toBeNull();
      expect(impBox).not.toBeNull();
      expect(pillBox).not.toBeNull();
      const topOffset = bannerBox!.height + impBox!.height;
      expect(pillBox!.y).toBeGreaterThanOrEqual(topOffset + 6);

      const cssVars = await page.evaluate(() => {
        const envH = getComputedStyle(document.documentElement).getPropertyValue("--env-banner-h").trim();
        const layoutEl = document.querySelector('[data-console-shell="true"], [data-floating-bar="true"]');
        const impH = layoutEl ? getComputedStyle(layoutEl).getPropertyValue("--impersonation-bar-h").trim() : "";
        return { envH, impH };
      });
      expect(cssVars.envH).toBe("22px");
      expect(parseFloat(cssVars.impH)).toBeGreaterThanOrEqual(Math.floor(impBox!.height) - 1);

      // Verify CDP reducedTransparency + reducedMotion on pill and grip
      const pillStyles = await pill.evaluate((el) => {
        const cs = getComputedStyle(el);
        return {
          backgroundColor: cs.backgroundColor,
          backdropFilter: cs.backdropFilter,
          transitionDuration: cs.transitionDuration,
          animationName: cs.animationName,
        };
      });
      expect(pillStyles.backgroundColor).toBe("rgb(251, 252, 251)");
      expect(pillStyles.backdropFilter).toBe("none");
      expect(pillStyles.transitionDuration).toBe("0s");
      expect(pillStyles.animationName).toBe("none");

      const gripStyles = await grip.evaluate((el) => {
        const cs = getComputedStyle(el);
        return { transitionDuration: cs.transitionDuration, animationName: cs.animationName };
      });
      expect(gripStyles.transitionDuration).toBe("0s");
      expect(gripStyles.animationName).toBe("none");

      // Step 4: Keyboard-only Console navigation + #C8197C :focus-visible
      await grip.focus();
      await page.keyboard.press("Tab");
      await page.keyboard.press("Shift+Tab");
      if (!(await grip.evaluate((el) => document.activeElement === el))) {
        await grip.focus();
        await page.keyboard.press("Shift+Tab");
        await page.keyboard.press("Tab");
      }
      await assertMagentaFocusRing(grip, "Console grip");

      await page.keyboard.press("Enter");
      await expect(getPositionControl(page, "Visor")).toBeDisabled();
      await expect(getPositionControl(page, "Left side")).toBeDisabled();

      const halfCtrl = getPositionControl(page, "Half down");
      await expect(halfCtrl).toBeVisible();
      await focusByKeyboard(page, halfCtrl);
      await assertMagentaFocusRing(halfCtrl, "Half down");
      await page.keyboard.press("Enter");
      await expect(shell).toHaveAttribute("data-console-position", "half");

      const panel = page.locator('[data-console-panel="true"]');
      await expect(panel).toBeVisible();
      const panelHalfBox = await panel.boundingBox();
      const pillHalfBox = await pill.boundingBox();
      expect(panelHalfBox).not.toBeNull();
      expect(pillHalfBox).not.toBeNull();
      expect(panelHalfBox!.y).toBeGreaterThanOrEqual(topOffset);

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
              if (cs.backgroundColor && cs.backgroundColor !== "rgba(0, 0, 0, 0)") bg = cs.backgroundColor;
              if (cs.backdropFilter && cs.backdropFilter !== "none") anyBlur = true;
              const ms = parseMaxDurationMs(cs.transitionDuration);
              if (ms > maxDurationMs) maxDurationMs = ms;
              if (cs.animationName && cs.animationName !== "none") anyAnim = true;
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

      // Step 5: Pre-Full down non-vacuous visibility -> Full down hiding -> Half down restoration (D2-R1)
      const zoomIn = getPrimaryChartZoomIn(page);
      const zoomOut = getPrimaryChartZoomOut(page);
      const btn3d = getPrimaryChartControl(page, "pk-3d-btn");
      const baseMap = getPrimaryChartBasemapToggle(page);
      const mapLayers = getPrimaryChartMapLayersButton(page);
      const allChartCtrls = [zoomIn, zoomOut, recenterButton, btn3d, baseMap, mapLayers];
      for (const ctrl of allChartCtrls) {
        await expect(ctrl).toBeVisible();
      }

      await grip.focus();
      await page.keyboard.press("Enter");
      const fullCtrl = getPositionControl(page, "Full down");
      await expect(fullCtrl).toBeVisible();
      await focusByKeyboard(page, fullCtrl);
      await expect(fullCtrl).toBeFocused();
      await page.keyboard.press("Space");
      await expect(shell).toHaveAttribute("data-console-position", "full");
      await expect(shell).toHaveAttribute("data-console-full", "true");
      for (const ctrl of allChartCtrls) {
        await expect(ctrl).toBeHidden();
      }
      await expect(getPrimaryChartAttribution(page)).toBeAttached();

      await grip.focus();
      await page.keyboard.press("Enter");
      const halfCtrlAgain = getPositionControl(page, "Half down");
      await expect(halfCtrlAgain).toBeVisible();
      await focusByKeyboard(page, halfCtrlAgain);
      await expect(halfCtrlAgain).toBeFocused();
      await page.keyboard.press("Enter");
      await expect(shell).toHaveAttribute("data-console-position", "half");
      const fullCleared = await shell.getAttribute("data-console-full");
      expect(fullCleared === null || fullCleared === "false" || fullCleared === "").toBe(true);
      for (const ctrl of allChartCtrls) {
        await expect(ctrl).toBeVisible();
      }

      // Step 6: Cmd/Ctrl+K UniversalSearch, Esc layering, breadcrumb focus ring, and /console/users zero nested forms (D10)
      await page.keyboard.press("ControlOrMeta+k");
      const searchDialog = page.getByRole("dialog", { name: "Universal search" });
      await expect(searchDialog).toBeVisible();
      await page.keyboard.press("Escape");
      await expect(searchDialog).toBeHidden();
      await expect(shell).toHaveAttribute("data-console-position", "half");

      await page.keyboard.press("ControlOrMeta+k");
      await expect(searchDialog).toBeVisible();
      const searchInput = searchDialog.getByRole("combobox");
      await searchInput.fill("Jane");
      await expect(
        searchDialog
          .getByRole("button", { name: /Jane Doe/i })
          .or(searchDialog.getByRole("link", { name: /Jane Doe/i }))
          .first(),
      ).toBeVisible();
      await searchInput.press("Enter");
      await expect(page).toHaveURL(new RegExp(`/provincetown/console/users/${IDS.userJane}$`));
      await expect(getBreadcrumb(page)).toContainText(/People\s*›\s*Jane Doe/);

      const breadcrumbLink = getBreadcrumb(page).getByRole("link", { name: "People", exact: true });
      await expect(breadcrumbLink).toBeVisible();
      for (let i = 0; i < 60; i++) {
        if (await breadcrumbLink.evaluate((el) => document.activeElement === el)) break;
        await page.keyboard.press("Tab");
      }
      if (!(await breadcrumbLink.evaluate((el) => document.activeElement === el))) {
        await breadcrumbLink.focus();
        await page.keyboard.press("Shift+Tab");
        await page.keyboard.press("Tab");
      }
      await assertMagentaFocusRing(breadcrumbLink, "Breadcrumb People link");
      await page.keyboard.press("Enter");
      await expect(page).toHaveURL(/\/provincetown\/console\/users$/);
      await expect(shell).toHaveAttribute("data-console-position", "half");

      const newPersonBtn = page.getByRole("button", { name: "New person" });
      if (await newPersonBtn.isVisible()) {
        await newPersonBtn.click();
      }
      await expect(page.getByRole("heading", { level: 2, name: "New person" })).toBeVisible();
      expect(await page.locator("form form").count()).toBe(0);

      await page.keyboard.press("Escape");
      await expect(shell).toHaveAttribute("data-console-position", "retracted");

      // Step 7: Role & permission isolation (sales.record gate + customer resident sheet + visitor /login?next=...)
      let stripSalesRecord = true;
      await page.route("**/api/v1/auth/me", async (route) => {
        if (!stripSalesRecord) {
          await route.fallback();
          return;
        }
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

      await consoleApp.gotoTown("/console/sell");
      await waitForChartReady(page);
      await expect(page).toHaveURL(/\/provincetown\/console\/permits\?tab=queue$/);
      expect(await page.getByRole("link", { name: "+ Sell a Product" }).count()).toBe(0);
      await expect(page.locator("aside#admin-sidebar")).not.toContainText("Sell a Product");
      stripSalesRecord = false;

      consoleApp.setPersona("customer");
      await consoleApp.gotoTown("/console/moorings");
      await expect(page).toHaveURL(/\/provincetown\/?$/);
      await waitForChartReady(page);
      expect(await shell.count()).toBe(0);
      expect(await pill.count()).toBe(0);
      expect(await grip.count()).toBe(0);

      await consoleApp.gotoTown("/applications");
      await expect(page.locator('[data-resident-sheet="1"]')).toBeVisible();
      expect(await grip.count()).toBe(0);

      consoleApp.setPersona("visitor");
      await consoleApp.gotoTown("/");
      await waitForChartReady(page);
      expect(await shell.count()).toBe(0);
      expect(await grip.count()).toBe(0);

      await consoleApp.gotoTown("/console/moorings");
      await expect(page).toHaveURL(/\/login\?next=%2Fprovincetown%2Fconsole%2Fmoorings/);
    });
  });
});
