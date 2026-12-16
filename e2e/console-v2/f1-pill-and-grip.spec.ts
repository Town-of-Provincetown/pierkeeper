import { expect, test } from "./fixtures";
import {
  clickChartCoord,
  getConsoleLocators,
  getMooringScreenPoint,
  getPositionControl,
  getPrimaryChartCanvas,
  mouseDragGrip,
  openPositionChooser,
  releaseMouseDrag,
  releaseTouchDrag,
  selectConsolePosition,
  touchDragGrip,
  waitForChartReady,
} from "./helpers";
import { IDS, MOORING_COORDS, WATER_COORDS } from "./mockData";

test.describe("F1 Tier 1: Floating Top Menu Pill & Console Grip", () => {
  test("[Tier 1] F1-T1-01 Admin on /provincetown/ renders floating Tideline glass pill, Console grip with touch-none on grip only, and hidden selection actions", async ({
    page,
    consoleApp,
  }) => {
    await consoleApp.gotoTown("/");
    await waitForChartReady(page);

    const { shell, pill, grip, selectionActions } = getConsoleLocators(page);
    await expect(shell).toHaveAttribute("data-console-position", "retracted");

    await expect(pill).toBeVisible();
    await expect(pill).toHaveClass(/tideline-glass-place/);
    const pillBox = await pill.boundingBox();
    expect(pillBox).not.toBeNull();
    expect(pillBox!.y).toBeGreaterThanOrEqual(8);
    expect(pillBox!.y).toBeLessThanOrEqual(32);
    expect(pillBox!.height).toBeLessThanOrEqual(96);

    const pillStyles = await pill.evaluate((el) => {
      const cs = getComputedStyle(el);
      return {
        backdropFilter: cs.backdropFilter,
        touchAction: cs.touchAction,
      };
    });
    expect(pillStyles.backdropFilter).toContain("blur(");
    expect(pillStyles.touchAction).not.toBe("none");

    await expect(grip).toBeVisible();
    await expect(grip).toContainText("Console");
    const gripCheck = await grip.evaluate((el) => {
      const role = el.getAttribute("role") ?? (el.tagName === "BUTTON" ? "button" : "");
      const label = (el.getAttribute("aria-label") ?? el.textContent ?? "").trim();
      const cs = getComputedStyle(el);
      const bodyTouch = getComputedStyle(document.body).touchAction;
      return {
        role,
        label,
        touchAction: cs.touchAction,
        bodyTouch,
      };
    });
    expect(gripCheck.role).toBe("button");
    expect(gripCheck.label).toMatch(/Console/i);
    expect(gripCheck.touchAction).toBe("none");
    expect(gripCheck.bodyTouch).not.toBe("none");

    const actionsCount = await selectionActions.count();
    if (actionsCount > 0) {
      await expect(selectionActions).toBeHidden();
    } else {
      expect(actionsCount).toBe(0);
    }
  });

  test("[Tier 1] F1-T1-02 Mouse drag on Console grip shows live data-console-preview destination and snaps into place on release", async ({
    page,
    consoleApp,
  }) => {
    await consoleApp.gotoTown("/");
    await waitForChartReady(page);
    const { shell } = getConsoleLocators(page);

    await mouseDragGrip(page, { x: 720, y: 450 }, { release: false });
    await expect(shell).toHaveAttribute("data-console-preview", "half");
    await expect(shell).toContainText(/Half down/i);
    await releaseMouseDrag(page);
    await expect(shell).toHaveAttribute("data-console-position", "half");
    const previewAfterHalf = await shell.getAttribute("data-console-preview");
    expect(previewAfterHalf === null || previewAfterHalf === "").toBe(true);

    await mouseDragGrip(page, { x: 720, y: 780 }, { release: false });
    await expect(shell).toHaveAttribute("data-console-preview", "full");
    await expect(shell).toContainText(/Full down/i);
    await releaseMouseDrag(page);
    await expect(shell).toHaveAttribute("data-console-position", "full");
    const previewAfterFull = await shell.getAttribute("data-console-preview");
    expect(previewAfterFull === null || previewAfterFull === "").toBe(true);

    await mouseDragGrip(page, { x: 720, y: 40 }, { release: false });
    await expect(shell).toHaveAttribute("data-console-preview", "retracted");
    await expect(shell).toContainText(/Retracted/i);
    await releaseMouseDrag(page);
    await expect(shell).toHaveAttribute("data-console-position", "retracted");

    await clickChartCoord(page, MOORING_COORDS[IDS.mooring114]);
    await expect(shell).toHaveAttribute("data-console-position", "visor");

    await mouseDragGrip(page, { x: 120, y: 320 }, { release: false });
    await expect(shell).toHaveAttribute("data-console-preview", "left");
    await expect(shell).toContainText(/Left side/i);
    await releaseMouseDrag(page);
    await expect(shell).toHaveAttribute("data-console-position", "left");
    const previewAfterLeft = await shell.getAttribute("data-console-preview");
    expect(previewAfterLeft === null || previewAfterLeft === "").toBe(true);
  });

  test.describe("phone touch grip drag", () => {
    test.use({ viewport: { width: 390, height: 844 }, hasTouch: true });

    test("[Tier 1] F1-T1-03 Touch drag on Console grip previews, snaps, and next tap is not swallowed", async ({
      page,
      consoleApp,
    }) => {
      await consoleApp.gotoTown("/");
      await waitForChartReady(page);
      const { shell, grip } = getConsoleLocators(page);

      await touchDragGrip(page, { x: 195, y: 422 }, { steps: 10, release: false });
      await expect(shell).toHaveAttribute("data-console-preview", "half");
      await releaseTouchDrag(page);

      await expect(shell).toHaveAttribute("data-console-position", "half");
      const previewAfter = await shell.getAttribute("data-console-preview");
      expect(previewAfter === null || previewAfter === "").toBe(true);

      const gripBox = await grip.boundingBox();
      expect(gripBox).not.toBeNull();
      await page.touchscreen.tap(gripBox!.x + gripBox!.width / 2, gripBox!.y + gripBox!.height / 2);
      await expect(getPositionControl(page, "Full down")).toBeVisible();
    });
  });

  test("[Tier 1] F1-T1-04 Click and keyboard (Enter, Space, Arrow keys) position selection", async ({
    page,
    consoleApp,
  }) => {
    await consoleApp.gotoTown("/");
    await waitForChartReady(page);
    const { shell, grip } = getConsoleLocators(page);

    await openPositionChooser(page);
    const labels = ["Retracted", "Visor", "Half down", "Full down", "Left side"] as const;
    for (const label of labels) {
      await expect(getPositionControl(page, label)).toBeVisible();
    }
    await expect(getPositionControl(page, "Visor")).toBeDisabled();
    await expect(getPositionControl(page, "Left side")).toBeDisabled();

    await getPositionControl(page, "Half down").click();
    await expect(shell).toHaveAttribute("data-console-position", "half");

    const focusByKeyboard = async (
      target: ReturnType<typeof getPositionControl>,
      keys: readonly string[],
    ) => {
      for (const key of keys) {
        if (await target.evaluate((el) => document.activeElement === el)) {
          return;
        }
        await page.keyboard.press(key);
      }
    };

    await grip.focus();
    await page.keyboard.press("Enter");
    const fullControl = getPositionControl(page, "Full down");
    await expect(fullControl).toBeVisible();

    await focusByKeyboard(fullControl, [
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
      "Tab",
      "Tab",
      "Tab",
      "Tab",
      "Tab",
      "Tab",
      "Tab",
      "Tab",
    ]);
    await expect(fullControl).toBeFocused();
    await page.keyboard.press("Enter");
    await expect(shell).toHaveAttribute("data-console-position", "full");

    await grip.focus();
    await page.keyboard.press("Enter");
    const retractedControl = getPositionControl(page, "Retracted");
    await expect(retractedControl).toBeVisible();
    await focusByKeyboard(retractedControl, [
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
      "ArrowDown",
      "ArrowDown",
      "ArrowDown",
      "ArrowDown",
      "ArrowDown",
      "Tab",
      "Tab",
      "Tab",
      "Tab",
      "Tab",
      "Tab",
      "Tab",
      "Tab",
    ]);
    await expect(retractedControl).toBeFocused();
    await page.keyboard.press("Space");
    await expect(shell).toHaveAttribute("data-console-position", "retracted");

    const focusInsideShell = await page.evaluate(
      () => document.activeElement?.closest('[data-console-shell="true"]') !== null,
    );
    expect(focusInsideShell).toBe(true);
  });

  test("[Tier 1] F1-T1-05 Retracted pill selection actions appear with selected record and vanish on clear", async ({
    page,
    consoleApp,
  }) => {
    await consoleApp.gotoTown("/");
    await waitForChartReady(page);
    const { shell, selectionActions } = getConsoleLocators(page);

    if ((await selectionActions.count()) > 0) {
      await expect(selectionActions).toBeHidden();
    }

    await clickChartCoord(page, MOORING_COORDS[IDS.mooring114]);
    await expect(shell).toHaveAttribute("data-console-position", "visor");

    await selectConsolePosition(page, "Retracted");
    await expect(selectionActions).toBeVisible();
    await expect(selectionActions).toContainText("M-114");
    const interactiveCount = await selectionActions.locator("button, a").count();
    expect(interactiveCount).toBeGreaterThanOrEqual(1);

    await selectConsolePosition(page, "Visor");
    await clickChartCoord(page, WATER_COORDS.openLowerRight);
    await expect(shell).toHaveAttribute("data-console-position", "retracted");

    if ((await selectionActions.count()) > 0) {
      await expect(selectionActions).toBeHidden();
    } else {
      expect(await selectionActions.count()).toBe(0);
    }
  });

  test("[Tier 1] F1-T1-06 Desktop 1440x900 pill and grip responsiveness on resize to 390x844 (zero overflow)", async ({
    page,
    consoleApp,
  }) => {
    await consoleApp.gotoTown("/");
    await waitForChartReady(page);
    const { pill, grip } = getConsoleLocators(page);

    await openPositionChooser(page);
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(1440);
    const desktopPill = await pill.boundingBox();
    expect(desktopPill).not.toBeNull();
    expect(desktopPill!.x).toBeGreaterThanOrEqual(0);
    expect(desktopPill!.x + desktopPill!.width).toBeLessThanOrEqual(1440);

    await page.keyboard.press("Escape");
    await expect(getPositionControl(page, "Half down")).toBeHidden();

    await page.setViewportSize({ width: 390, height: 844 });
    await page.waitForTimeout(100);
    const phonePill = await pill.boundingBox();
    const phoneGrip = await grip.boundingBox();
    expect(phonePill).not.toBeNull();
    expect(phoneGrip).not.toBeNull();
    expect(phonePill!.x).toBeGreaterThanOrEqual(0);
    expect(phonePill!.x + phonePill!.width).toBeLessThanOrEqual(390);
    expect(phoneGrip!.height).toBeGreaterThanOrEqual(44);

    await openPositionChooser(page);
    for (const label of ["Retracted", "Visor", "Half down", "Full down", "Left side"] as const) {
      const ctrl = getPositionControl(page, label);
      await expect(ctrl).toBeVisible();
      const box = await ctrl.boundingBox();
      expect(box).not.toBeNull();
      expect(box!.height).toBeGreaterThanOrEqual(44);
    }

    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
  });

  test.describe("phone 390x844 touch pill and grip targets", () => {
    test.use({ viewport: { width: 390, height: 844 }, hasTouch: true });

    test("[Tier 1] F1-T1-06b Phone 390x844 touch pill, grip, and position controls meet >= 44px targets with zero overflow", async ({
      page,
      consoleApp,
    }) => {
      await consoleApp.gotoTown("/");
      await waitForChartReady(page);
      const { pill, grip } = getConsoleLocators(page);
      await expect(pill).toBeVisible();
      await expect(grip).toBeVisible();

      const phonePill = await pill.boundingBox();
      const phoneGrip = await grip.boundingBox();
      expect(phonePill).not.toBeNull();
      expect(phoneGrip).not.toBeNull();
      expect(phonePill!.x).toBeGreaterThanOrEqual(0);
      expect(phonePill!.x + phonePill!.width).toBeLessThanOrEqual(390);
      expect(phoneGrip!.height).toBeGreaterThanOrEqual(44);

      await grip.tap();
      for (const label of ["Retracted", "Visor", "Half down", "Full down", "Left side"] as const) {
        const ctrl = getPositionControl(page, label);
        await expect(ctrl).toBeVisible();
        const box = await ctrl.boundingBox();
        expect(box).not.toBeNull();
        expect(box!.height).toBeGreaterThanOrEqual(44);
      }

      expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
    });
  });

  test("[Tier 1] F1-T1-07 Platform Superuser on apex / sees unified Console pill + grip over Region chart", async ({
    page,
    consoleApp,
  }) => {
    consoleApp.setPersona("super");
    await consoleApp.gotoApex("/");
    await waitForChartReady(page);

    const { shell, pill, grip } = getConsoleLocators(page);
    await expect(shell).toHaveAttribute("data-console-position", "retracted");
    await expect(pill).toBeVisible();
    await expect(grip).toBeVisible();
    await expect(grip).toContainText("Console");

    await selectConsolePosition(page, "Half down");
    await expect(shell).toHaveAttribute("data-console-position", "half");

    await page.locator("aside#admin-sidebar").getByRole("link", { name: "Authority", exact: true }).click();
    await expect(page).toHaveURL(/\/console\/authorities$/);
    await expect(getPrimaryChartCanvas(page)).toBeVisible();
    expect(await page.locator('[data-testid="map-frame-park"] .maplibregl-canvas').count()).toBe(0);
  });
});

test.describe("F1 Tier 2: Pill & Grip Boundary & Corner Cases", () => {
  test("[Tier 2] F1-T2-01 Cancelled and tiny drag (<8px jitter & Escape mid-drag) snap back cleanly", async ({
    page,
    consoleApp,
  }) => {
    await consoleApp.gotoTown("/");
    await waitForChartReady(page);
    const { shell, grip } = getConsoleLocators(page);

    await expect(grip).toBeVisible();
    const gripBox = await grip.boundingBox();
    expect(gripBox).not.toBeNull();
    const cx = gripBox!.x + gripBox!.width / 2;
    const cy = gripBox!.y + gripBox!.height / 2;

    await page.mouse.move(cx, cy);
    await page.mouse.down();
    await page.mouse.move(cx + 2, cy + 4, { steps: 2 });
    await page.mouse.up();
    await expect(shell).toHaveAttribute("data-console-position", "retracted");
    const previewAfterTiny = await shell.getAttribute("data-console-preview");
    expect(previewAfterTiny === null || previewAfterTiny === "").toBe(true);

    await selectConsolePosition(page, "Half down");
    await mouseDragGrip(page, { x: 720, y: 780 }, { release: false, cancelKey: "Escape" });
    await releaseMouseDrag(page);

    await expect(shell).toHaveAttribute("data-console-position", "half");
    const previewAfterEsc = await shell.getAttribute("data-console-preview");
    expect(previewAfterEsc === null || previewAfterEsc === "").toBe(true);
  });

  test("[Tier 2] F1-T2-02 Dragging or activating Visor or Left side while unselected is blocked cleanly", async ({
    page,
    consoleApp,
  }) => {
    await consoleApp.gotoTown("/");
    await waitForChartReady(page);
    const { shell } = getConsoleLocators(page);

    await openPositionChooser(page);
    const visorCtrl = getPositionControl(page, "Visor");
    const leftCtrl = getPositionControl(page, "Left side");
    await expect(visorCtrl).toBeDisabled();
    await expect(leftCtrl).toBeDisabled();

    await mouseDragGrip(page, { x: 720, y: 205 }, { release: false });
    const visorZonePreview = await shell.getAttribute("data-console-preview");
    expect(visorZonePreview).not.toBe("visor");
    await releaseMouseDrag(page);
    expect(await shell.getAttribute("data-console-position")).not.toBe("visor");

    await mouseDragGrip(page, { x: 120, y: 320 }, { release: false });
    const leftZonePreview = await shell.getAttribute("data-console-preview");
    expect(leftZonePreview).not.toBe("left");
    await releaseMouseDrag(page);
    expect(await shell.getAttribute("data-console-position")).not.toBe("left");
  });

  test("[Tier 2] F1-T2-03 Selecting a record unlocks Visor and Left side immediately", async ({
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
    await expect(page).toHaveURL(new RegExp(`/provincetown/console/moorings/${IDS.mooring114}`));

    await openPositionChooser(page);
    await expect(getPositionControl(page, "Visor")).toBeEnabled();
    await expect(getPositionControl(page, "Left side")).toBeEnabled();

    await selectConsolePosition(page, "Visor");
    await expect(shell).toHaveAttribute("data-console-position", "visor");
    await expect(shell).toContainText("M-114");
  });

  test("[Tier 2] F1-T2-04 Mouse drag releasing outside grip does not swallow the very next click", async ({
    page,
    consoleApp,
  }) => {
    await consoleApp.gotoTown("/");
    await waitForChartReady(page);
    const { shell, grip } = getConsoleLocators(page);

    await mouseDragGrip(page, { x: 720, y: 450 }, { release: true });
    await expect(shell).toHaveAttribute("data-console-position", "half");

    await grip.click();
    await expect(getPositionControl(page, "Full down")).toBeVisible();
    await expect(getPositionControl(page, "Retracted")).toBeVisible();
  });

  test("[Tier 2] F1-T2-05 Non-admin customer and visitor have zero Console pill/grip/shell access while admin mounts Console", async ({
    page,
    consoleApp,
  }) => {
    await consoleApp.gotoTown("/");
    await waitForChartReady(page);
    const { shell, pill, grip } = getConsoleLocators(page);
    await expect(shell).toBeVisible();
    await expect(pill).toBeVisible();
    await expect(grip).toBeVisible();

    consoleApp.setPersona("customer");
    await consoleApp.gotoTown("/");
    await waitForChartReady(page);
    expect(await shell.count()).toBe(0);
    expect(await pill.count()).toBe(0);
    expect(await grip.count()).toBe(0);

    await consoleApp.gotoTown("/console/moorings");
    await expect(page).toHaveURL(/\/provincetown\/?$/);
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
    await expect(page).toHaveURL(/\/login\?next=/);
  });

  test.describe("envBanner + impersonation bar offsets", () => {
    test.use({ envBanner: true, persona: "impersonating" });

    test("[Tier 2] F1-T2-06 Environment banner and impersonation bar clear pill and grip at 1440x900 and 390x844", async ({
      page,
      consoleApp,
    }) => {
      for (const vp of [
        { width: 1440, height: 900 },
        { width: 390, height: 844 },
      ]) {
        await page.setViewportSize(vp);
        await consoleApp.gotoTown("/");
        await waitForChartReady(page);

        const banner = page.locator('body > div[role="note"]');
        const impBar = page.getByRole("region", { name: "Impersonation status" });
        const { shell, pill, grip } = getConsoleLocators(page);

        await expect(banner).toBeVisible();
        await expect(impBar).toBeVisible();
        await expect(pill).toBeVisible();
        await expect(grip).toBeVisible();

        const impBox = await impBar.boundingBox();
        const pillBox = await pill.boundingBox();
        const gripBox = await grip.boundingBox();
        expect(impBox).not.toBeNull();
        expect(pillBox).not.toBeNull();
        expect(gripBox).not.toBeNull();

        const vars = await page.evaluate(() => {
          const rootEnv = getComputedStyle(document.documentElement).getPropertyValue("--env-banner-h").trim();
          const shellEl = document.querySelector('[data-console-shell="true"]');
          const impH = shellEl ? getComputedStyle(shellEl).getPropertyValue("--impersonation-bar-h").trim() : "";
          return { rootEnv, impH };
        });
        expect(vars.rootEnv).toBe("22px");
        expect(parseFloat(vars.impH)).toBeGreaterThanOrEqual(Math.floor(impBox!.height) - 1);
        expect(pillBox!.y).toBeGreaterThanOrEqual(impBox!.y + impBox!.height + 6);
        expect(gripBox!.y).toBeGreaterThanOrEqual(pillBox!.y);

        await openPositionChooser(page);
        await expect(getPositionControl(page, "Half down")).toBeVisible();
        await expect(shell).toHaveAttribute("data-console-position", "retracted");
        await expect(page.getByRole("button", { name: "Return to my account" })).toBeVisible();
      }
    });
  });

  test("[Tier 2] F1-T2-07 Escape closes position popover, UniversalSearch, and Feedback dialog before affecting Console position", async ({
    page,
    consoleApp,
  }) => {
    await consoleApp.gotoTown("/");
    await waitForChartReady(page);
    const { shell } = getConsoleLocators(page);

    await selectConsolePosition(page, "Half down");
    await expect(shell).toHaveAttribute("data-console-position", "half");

    await openPositionChooser(page);
    await page.keyboard.press("Escape");
    await expect(shell).toHaveAttribute("data-console-position", "half");

    await page.keyboard.press("ControlOrMeta+k");
    const searchDialog = page.getByRole("dialog", { name: "Universal search" });
    await expect(searchDialog).toBeVisible();
    await page.keyboard.press("Escape");
    await expect(searchDialog).toBeHidden();
    await expect(shell).toHaveAttribute("data-console-position", "half");

    await page.locator('button[data-feedback-button="true"]').click();
    const feedbackDialog = page.getByRole("dialog");
    await expect(feedbackDialog).toBeVisible();
    await page.keyboard.press("Escape");
    await expect(feedbackDialog).toBeHidden();
    await expect(shell).toHaveAttribute("data-console-position", "half");
  });
});
