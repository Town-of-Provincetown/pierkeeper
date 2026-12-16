import { expect, test } from "./fixtures";
import {
  clickChartCoord,
  getConsoleLocators,
  getMooringScreenPoint,
  getPrimaryChartMarker,
  measureMooringCentroid,
  selectConsolePosition,
  waitForChartReady,
} from "./helpers";
import { IDS, MOORING_COORDS, WATER_COORDS } from "./mockData";

test.describe("F7 Tier 1: Live-Chart Placement / Move Preview & Confirm/Cancel", () => {
  test("[Tier 1] F7-T1-1 MooringPage Move mooring + water click previews marker and placement bar while keeping Console open", async ({
    page,
    consoleApp,
  }) => {
    await consoleApp.gotoTown(`/console/moorings/${IDS.mooring114}`);
    await waitForChartReady(page);

    const { shell, placementBar } = getConsoleLocators(page);
    await expect(shell).toHaveAttribute("data-console-position", "half");

    await page.getByRole("button", { name: "Move mooring" }).click();
    const validateDone = page.waitForResponse(
      (res) => res.url().includes("/moorings/validate") && res.request().method() === "POST",
    );
    const spotPt = await clickChartCoord(page, WATER_COORDS.validMoveSpot);
    await validateDone;

    await expect(shell).toHaveAttribute("data-console-position", "half");
    const marker = getPrimaryChartMarker(page);
    await expect(marker).toBeVisible();
    const markerBox = await marker.boundingBox();
    expect(markerBox).not.toBeNull();
    const markerCenter = {
      x: markerBox!.x + markerBox!.width / 2,
      y: markerBox!.y + markerBox!.height / 2,
    };
    expect(Math.hypot(markerCenter.x - spotPt.x, markerCenter.y - spotPt.y)).toBeLessThanOrEqual(16);

    await expect(placementBar).toBeVisible();
    await expect(placementBar).toContainText("42.04711");
    await expect(placementBar).toContainText("-70.18586");
    await expect(placementBar).toContainText(/Valid/i);
    await expect(placementBar.getByRole("button", { name: "Confirm" })).toBeVisible();
    await expect(placementBar.getByRole("button", { name: "Cancel" })).toBeVisible();
  });

  test("[Tier 1] F7-T1-2 Moving Console across Half down -> Left side -> Visor -> Half down preserves proposed coords and marker position", async ({
    page,
    consoleApp,
  }) => {
    await consoleApp.gotoTown(`/console/moorings/${IDS.mooring114}`);
    await waitForChartReady(page);
    const { shell, placementBar } = getConsoleLocators(page);
    await expect(shell).toHaveAttribute("data-console-position", "half");

    await page.getByRole("button", { name: "Move mooring" }).click();
    await clickChartCoord(page, WATER_COORDS.validMoveSpot);

    const marker = getPrimaryChartMarker(page);
    await expect(marker).toBeVisible();
    await expect(placementBar).toBeVisible();
    const initialBox = await marker.boundingBox();
    expect(initialBox).not.toBeNull();

    for (const pos of ["Left side", "Visor", "Half down"] as const) {
      await selectConsolePosition(page, pos);
      await expect(placementBar).toBeVisible();
      await expect(placementBar).toContainText("42.04711");
      await expect(placementBar).toContainText("-70.18586");
      const currentBox = await marker.boundingBox();
      expect(currentBox).not.toBeNull();
      expect(Math.abs(currentBox!.x - initialBox!.x)).toBeLessThanOrEqual(1);
      expect(Math.abs(currentBox!.y - initialBox!.y)).toBeLessThanOrEqual(1);
    }
  });

  test("[Tier 1] F7-T1-3 Confirm sends PUT /admin/moorings/:id, updates chart & details, and clears draft", async ({
    page,
    consoleApp,
  }) => {
    await consoleApp.gotoTown(`/console/moorings/${IDS.mooring114}`);
    await waitForChartReady(page);
    const { shell, placementBar } = getConsoleLocators(page);
    await expect(shell).toHaveAttribute("data-console-position", "half");

    await page.getByRole("button", { name: "Move mooring" }).click();
    const valRespPromise = page.waitForResponse(
      (res) => res.url().includes("/moorings/validate") && res.request().method() === "POST",
    );
    await clickChartCoord(page, WATER_COORDS.validMoveSpot);
    await valRespPromise;

    let sentCoords: number[] | null = null;
    const putPromise = page.waitForResponse(async (res) => {
      if (res.url().includes(`/admin/moorings/${IDS.mooring114}`) && res.request().method() === "PUT") {
        const body = res.request().postDataJSON() as { geom?: { coordinates?: number[] } } | null;
        sentCoords = body?.geom?.coordinates ?? null;
        return true;
      }
      return false;
    });

    await placementBar.getByRole("button", { name: "Confirm" }).click();
    await putPromise;

    expect(sentCoords).not.toBeNull();
    expect(Math.abs(sentCoords![0] - WATER_COORDS.validMoveSpot[0])).toBeLessThan(0.0002);
    expect(Math.abs(sentCoords![1] - WATER_COORDS.validMoveSpot[1])).toBeLessThan(0.0002);

    await expect(placementBar).toBeHidden();
    await expect(getPrimaryChartMarker(page)).toHaveCount(0);
    await expect(shell).toContainText("42.04711");
    await expect(shell).toContainText("-70.18586");

    const movedPt = await getMooringScreenPoint(page, WATER_COORDS.validMoveSpot);
    const movedCentroid = await measureMooringCentroid(page, {
      centerX: movedPt.x,
      centerY: movedPt.y,
      radiusPx: 22,
      kind: "available",
    });
    expect(movedCentroid.pixelCount).toBeGreaterThanOrEqual(10);
  });

  test("[Tier 1] F7-T1-4 Cancel discards proposed position, keeps original mooring coordinates, and sends zero PUT calls", async ({
    page,
    consoleApp,
  }) => {
    let putCount = 0;
    page.on("request", (req) => {
      if (req.method() === "PUT" && req.url().includes(`/admin/moorings/${IDS.mooring114}`)) {
        putCount += 1;
      }
    });

    await consoleApp.gotoTown(`/console/moorings/${IDS.mooring114}`);
    await waitForChartReady(page);
    const { shell, placementBar } = getConsoleLocators(page);
    await expect(shell).toHaveAttribute("data-console-position", "half");

    await page.getByRole("button", { name: "Move mooring" }).click();
    await clickChartCoord(page, WATER_COORDS.validMoveSpot);
    await expect(placementBar).toBeVisible();
    await expect(getPrimaryChartMarker(page)).toHaveCount(1);

    await placementBar.getByRole("button", { name: "Cancel" }).click();
    await expect(placementBar).toBeHidden();
    await expect(getPrimaryChartMarker(page)).toHaveCount(0);
    await expect(shell).toContainText("42.04860");
    await expect(shell).toContainText("-70.18568");
    expect(putCount).toBe(0);
  });

  test("[Tier 1] F7-T1-5 AdminReview live-chart placement: start placement, click water, toggle Console, and Confirm", async ({
    page,
    consoleApp,
  }) => {
    await consoleApp.gotoTown(`/console/applications/${IDS.appPending}`);
    await waitForChartReady(page);
    const { shell, placementBar } = getConsoleLocators(page);
    await expect(shell).toHaveAttribute("data-console-position", "half");

    await page.getByLabel(/Permit number/i).fill("M-2026-041");
    await page
      .getByRole("button", { name: /^(Place on chart|Move pin on chart|Move on chart|Place mooring)$/i })
      .first()
      .click();

    await clickChartCoord(page, WATER_COORDS.validMoveSpot);
    await expect(placementBar).toBeVisible();
    await expect(placementBar).toContainText("42.04711");

    await selectConsolePosition(page, "Visor");
    await expect(placementBar).toContainText("42.04711");
    await selectConsolePosition(page, "Half down");
    await expect(placementBar).toContainText("42.04711");

    let postedPoint: number[] | null = null;
    let submitRequestCount = 0;
    const isSubmitUrl = (url: string) =>
      url.includes(`/admin/applications/${IDS.appPending}/grant`) ||
      url.includes(`/admin/applications/${IDS.appPending}/propose`);

    const onRequest = (req: { method(): string; url(): string; postDataJSON(): unknown }) => {
      if (req.method() === "POST" && isSubmitUrl(req.url())) {
        submitRequestCount += 1;
        const body = req.postDataJSON() as { point?: { coordinates?: number[] } } | null;
        if (body?.point?.coordinates) {
          postedPoint = body.point.coordinates;
        }
      }
    };
    page.on("request", onRequest);

    const postPromise = page.waitForResponse((res) => res.request().method() === "POST" && isSubmitUrl(res.url()));

    try {
      await placementBar.getByRole("button", { name: "Confirm" }).click();
      await Promise.race([
        postPromise,
        placementBar.waitFor({ state: "hidden" }),
      ]);
      if (submitRequestCount === 0) {
        await Promise.race([
          postPromise.then(() => "posted"),
          page.waitForTimeout(250).then(() => "idle"),
        ]);
      }
      if (submitRequestCount === 0) {
        const approveBtn = page.getByRole("button", { name: /Approve & place mooring|Propose changes/i }).first();
        await expect(approveBtn).toBeVisible();
        await approveBtn.click();
      }
      await postPromise;
    } finally {
      page.off("request", onRequest);
    }

    expect(submitRequestCount).toBe(1);
    expect(postedPoint).not.toBeNull();
    expect(Math.abs(postedPoint![0] - WATER_COORDS.validMoveSpot[0])).toBeLessThan(0.0002);
    expect(Math.abs(postedPoint![1] - WATER_COORDS.validMoveSpot[1])).toBeLessThan(0.0002);
    await expect(shell).toContainText(/M-2026-041|Proposed|Granted/i);
  });
});

test.describe("F7 Tier 2: Hazards, Server 422 Recovery, Pin Drag, Visor Precedence & Mobile", () => {
  test("[Tier 2] F7-T2-1 Hazard water validation previews (too_close_to_mooring, in_restricted_area, outside_mooring_field) and recovery", async ({
    page,
    consoleApp,
  }) => {
    await consoleApp.gotoTown(`/console/moorings/${IDS.mooring114}`);
    await waitForChartReady(page);
    const { shell, placementBar } = getConsoleLocators(page);
    await expect(shell).toHaveAttribute("data-console-position", "half");

    await page.getByRole("button", { name: "Move mooring" }).click();

    const hazards: Array<{ coord: readonly [number, number]; pattern: RegExp }> = [
      { coord: WATER_COORDS.tooCloseToM115, pattern: /Too close to another mooring/i },
      { coord: WATER_COORDS.inRestrictedArea, pattern: /Inside restricted area|Ferry Approach Channel/i },
      { coord: WATER_COORDS.outsideField, pattern: /outside any mooring field/i },
    ];

    const confirmBtn = placementBar.getByRole("button", { name: "Confirm" });
    for (const h of hazards) {
      const valDone = page.waitForResponse(
        (res) => res.url().includes("/moorings/validate") && res.request().method() === "POST",
      );
      await clickChartCoord(page, h.coord);
      await valDone;
      await expect(placementBar).toBeVisible();
      await expect(placementBar).toContainText(h.pattern);
      await expect(confirmBtn).toBeDisabled();
    }

    const validDone = page.waitForResponse(
      (res) => res.url().includes("/moorings/validate") && res.request().method() === "POST",
    );
    await clickChartCoord(page, WATER_COORDS.validMoveSpot);
    await validDone;
    await expect(placementBar).toContainText(/Valid/i);
    await expect(confirmBtn).toBeEnabled();
  });

  test("[Tier 2] F7-T2-2 Server 422 error recovery on Confirm preserves draft and allows retry to valid spot", async ({
    page,
    consoleApp,
  }) => {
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

    await consoleApp.gotoTown(`/console/moorings/${IDS.mooring114}`);
    await waitForChartReady(page);
    const { shell, placementBar } = getConsoleLocators(page);
    await expect(shell).toHaveAttribute("data-console-position", "half");

    await page.getByRole("button", { name: "Move mooring" }).click();
    await clickChartCoord(page, WATER_COORDS.validMoveSpot);
    await expect(placementBar).toContainText("42.04711");

    const failedPut = page.waitForResponse(
      (res) => res.url().includes(`/admin/moorings/${IDS.mooring114}`) && res.request().method() === "PUT",
    );
    await placementBar.getByRole("button", { name: "Confirm" }).click();
    expect((await failedPut).status()).toBe(422);

    await expect(page.getByText(/That location isn't allowed/i).first()).toBeVisible();
    await expect(placementBar).toBeVisible();
    await expect(placementBar).toContainText("42.04711");
    await expect(getPrimaryChartMarker(page)).toHaveCount(1);

    await clickChartCoord(page, WATER_COORDS.openLowerRight);
    const retryPut = page.waitForResponse(
      (res) => res.url().includes(`/admin/moorings/${IDS.mooring114}`) && res.request().method() === "PUT",
    );
    await placementBar.getByRole("button", { name: "Confirm" }).click();
    expect((await retryPut).status()).toBe(204);

    await expect(placementBar).toBeHidden();
    await expect(shell).toContainText("42.04698");
    await expect(shell).toContainText("-70.18252");
  });

  test("[Tier 2] F7-T2-3 Dragging .maplibregl-marker pin updates coordinates, re-validates, and survives Console moves", async ({
    page,
    consoleApp,
  }) => {
    await consoleApp.gotoTown(`/console/moorings/${IDS.mooring114}`);
    await waitForChartReady(page);
    const { shell, placementBar } = getConsoleLocators(page);
    await expect(shell).toHaveAttribute("data-console-position", "half");

    await page.getByRole("button", { name: "Move mooring" }).click();
    const initialValDone = page.waitForResponse(
      (res) => res.url().includes("/moorings/validate") && res.request().method() === "POST",
    );
    await clickChartCoord(page, WATER_COORDS.validMoveSpot);
    await initialValDone;

    const marker = getPrimaryChartMarker(page);
    await expect(marker).toBeVisible();
    const box = await marker.boundingBox();
    expect(box).not.toBeNull();
    const spotPt = await getMooringScreenPoint(page, WATER_COORDS.validMoveSpot);
    const start = { x: Math.round(box!.x + box!.width / 2), y: Math.round(box!.y + box!.height / 2) };
    const target = await getMooringScreenPoint(page, WATER_COORDS.openLowerRight);
    const dragEnd = {
      x: Math.round(target.x + (start.x - spotPt.x)),
      y: Math.round(target.y + (start.y - spotPt.y)),
    };

    const valDone = page.waitForResponse((res) => {
      if (!res.url().includes("/moorings/validate") || res.request().method() !== "POST") {
        return false;
      }
      try {
        const body = res.request().postDataJSON() as { point?: { coordinates?: number[] } } | null;
        const coords = body?.point?.coordinates;
        if (!Array.isArray(coords) || coords.length < 2) return false;
        const [lng, lat] = coords;
        return Math.abs(lat - 42.04698) < 0.0002 && Math.abs(lng - -70.18252) < 0.0002;
      } catch {
        return false;
      }
    });
    await page.mouse.move(start.x, start.y);
    await page.mouse.down();
    await page.mouse.move(dragEnd.x, dragEnd.y, { steps: 8 });
    await page.mouse.up();
    await valDone;

    await expect(placementBar).toContainText("42.0469");
    await expect(placementBar).toContainText("-70.1825");

    await selectConsolePosition(page, "Visor");
    await expect(placementBar).toContainText("42.0469");
    await selectConsolePosition(page, "Half down");
    await expect(placementBar).toContainText("42.0469");
  });

  test("[Tier 2] F7-T2-4 Water click in Visor during active placement/move does not trigger empty-water retraction", async ({
    page,
    consoleApp,
  }) => {
    await consoleApp.gotoTown(`/console/moorings/${IDS.mooring114}`);
    await waitForChartReady(page);
    const { shell, placementBar } = getConsoleLocators(page);
    await expect(shell).toHaveAttribute("data-console-position", "half");

    await page.getByRole("button", { name: "Move mooring" }).click();
    await clickChartCoord(page, WATER_COORDS.validMoveSpot);
    await selectConsolePosition(page, "Visor");
    await expect(shell).toHaveAttribute("data-console-position", "visor");

    await clickChartCoord(page, WATER_COORDS.openLowerRight);
    await expect(shell).toHaveAttribute("data-console-position", "visor");
    await expect(shell).toContainText("M-114");
    await expect(placementBar).toBeVisible();
    await expect(placementBar).toContainText("42.04698");

    await placementBar.getByRole("button", { name: "Cancel" }).click();
    await expect(placementBar).toBeHidden();

    await clickChartCoord(page, WATER_COORDS.openLowerRight);
    await expect(shell).toHaveAttribute("data-console-position", "retracted");
  });

  test.describe("phone 390x844 touch placement and Confirm", () => {
    test.use({ viewport: { width: 390, height: 844 }, hasTouch: true });

    test("[Tier 2] F7-T2-5 Phone 390x844 touch Move mooring water tap, Visor switch, and Confirm", async ({
      page,
      consoleApp,
    }) => {
      await consoleApp.gotoTown(`/console/moorings/${IDS.mooring114}`);
      await waitForChartReady(page);
      const { shell, placementBar } = getConsoleLocators(page);
      await expect(shell).toHaveAttribute("data-console-position", "half");

      await page.getByRole("button", { name: "Move mooring" }).tap();
      const validPt = await getMooringScreenPoint(page, WATER_COORDS.validMoveSpot);
      await page.touchscreen.tap(validPt.x, validPt.y);

      await expect(placementBar).toBeVisible();
      await expect(placementBar).toContainText("42.04711");

      await selectConsolePosition(page, "Visor");
      await expect(placementBar).toBeVisible();
      await expect(getPrimaryChartMarker(page)).toBeVisible();

      const putDone = page.waitForResponse(
        (res) => res.url().includes(`/admin/moorings/${IDS.mooring114}`) && res.request().method() === "PUT",
      );
      await placementBar.getByRole("button", { name: "Confirm" }).tap();
      await putDone;

      await expect(placementBar).toBeHidden();
      await expect(shell).toContainText("42.04711");
    });
  });
});
