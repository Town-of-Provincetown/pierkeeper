import { expect, test } from "./fixtures";
import {
  emulateAccessibilityMedia,
  getMooringScreenPoint,
  getPrimaryChartCanvas,
  getPrimaryChartZoomIn,
  measureMooringCentroid,
  probeWebGL2,
  readPointerCoordsAt,
  waitForChartReady,
} from "./helpers";
import { IDS, MOORING_COORDS } from "./mockData";

test("1. desktop 1440x900 admin renders live WebGL2 SwiftShader harbor canvas cleanly", async ({
  page,
  consoleApp,
}) => {
  await consoleApp.gotoTown("/");
  const box = await waitForChartReady(page);
  expect(box.width).toBe(1440);
  expect(box.height).toBe(900);

  const webgl = await probeWebGL2(page);
  expect(webgl.ok).toBe(true);
  expect(webgl.version).toContain("WebGL 2.0");
  expect(webgl.renderer).toMatch(/SwiftShader/i);

  await expect(getPrimaryChartZoomIn(page)).toBeVisible();
  expect(consoleApp.unhandledApiRequests).toEqual([]);
  expect(consoleApp.pageErrors).toEqual([]);
  expect(consoleApp.consoleErrors).toEqual([]);
});

test.describe("phone 390x844 touch viewport", () => {
  test.use({ viewport: { width: 390, height: 844 }, hasTouch: true });

  test("2. phone 390x844 admin renders live map canvas across full viewport cleanly", async ({
    page,
    consoleApp,
  }) => {
    await consoleApp.gotoTown("/");
    const box = await waitForChartReady(page);
    expect(box.width).toBe(390);
    expect(box.height).toBe(844);

    const touchSupport = await page.evaluate(() => "ontouchstart" in window || navigator.maxTouchPoints > 0);
    expect(touchSupport).toBe(true);
    await expect(getPrimaryChartCanvas(page)).toBeVisible();
  });
});

test("3. Web Mercator projection aligns with pointer-coords and detects M-114 pixel centroid", async ({
  page,
  consoleApp,
}) => {
  await consoleApp.gotoTown("/");
  await waitForChartReady(page);

  const m114 = MOORING_COORDS[IDS.mooring114];
  const pt = await getMooringScreenPoint(page, m114);
  const readout = await readPointerCoordsAt(page, pt.x, pt.y);

  expect(Math.abs(readout.lat - m114[1])).toBeLessThan(0.0005);
  expect(Math.abs(readout.lng - m114[0])).toBeLessThan(0.0005);

  const centroid = await measureMooringCentroid(page, {
    centerX: pt.x,
    centerY: pt.y,
    kind: "available",
  });
  expect(centroid.pixelCount).toBeGreaterThanOrEqual(10);
  expect(Math.hypot(centroid.x - pt.x, centroid.y - pt.y)).toBeLessThanOrEqual(2.5);
});

test.describe("accessibility media emulation", () => {
  test.use({ reducedMotion: "reduce", reducedTransparency: "reduce" });

  test("4. CDP reduced-transparency and reduced-motion apply to .tideline-glass-place", async ({
    page,
    consoleApp,
  }) => {
    await consoleApp.gotoTown("/");
    await waitForChartReady(page);

    const media = await page.evaluate(() => ({
      reducedTransparency: window.matchMedia("(prefers-reduced-transparency: reduce)").matches,
      reducedMotion: window.matchMedia("(prefers-reduced-motion: reduce)").matches,
    }));
    expect(media.reducedTransparency).toBe(true);
    expect(media.reducedMotion).toBe(true);

    const glass = page.locator(".tideline-glass-place").first();
    await expect(glass).toBeVisible();
    const styles = await glass.evaluate((el) => {
      const cs = getComputedStyle(el);
      return {
        backgroundColor: cs.backgroundColor,
        backdropFilter: cs.backdropFilter,
        transitionDuration: cs.transitionDuration,
      };
    });
    expect(styles.backgroundColor).toBe("rgb(251, 252, 251)");
    expect(styles.backdropFilter).toBe("none");
    expect(styles.transitionDuration).toBe("0s");

    await emulateAccessibilityMedia(page, { reducedTransparency: "no-preference" });
    const afterToggle = await page.evaluate(() => ({
      reducedTransparency: window.matchMedia("(prefers-reduced-transparency: reduce)").matches,
      reducedMotion: window.matchMedia("(prefers-reduced-motion: reduce)").matches,
    }));
    expect(afterToggle.reducedTransparency).toBe(false);
    expect(afterToggle.reducedMotion).toBe(true);
  });
});

test.describe("environment banner and impersonation chrome offsets", () => {
  test.use({ envBanner: true, persona: "impersonating" });

  test("5. envBanner and impersonating persona set --env-banner-h and --impersonation-bar-h", async ({
    page,
    consoleApp,
  }) => {
    await consoleApp.gotoTown("/");
    await waitForChartReady(page);

    const banner = page.getByRole("note");
    await expect(banner).toBeVisible();
    await expect(banner).toContainText("STAGING");

    const impBar = page.getByRole("region", { name: "Impersonation status" });
    await expect(impBar).toBeVisible();
    const impBox = await impBar.boundingBox();
    expect(impBox).not.toBeNull();
    expect(impBox!.height).toBeGreaterThan(20);

    const cssVars = await page.evaluate(() => {
      const rootVal = getComputedStyle(document.documentElement).getPropertyValue("--env-banner-h").trim();
      const layoutEl = document.querySelector("[data-floating-bar='true'], [data-console-shell='true']");
      const impVal = layoutEl ? getComputedStyle(layoutEl).getPropertyValue("--impersonation-bar-h").trim() : "";
      const pill = document.querySelector(".tideline-glass-place");
      const pillTop = pill ? pill.getBoundingClientRect().top : 0;
      return { rootVal, impVal, pillTop };
    });

    expect(cssVars.rootVal).toBe("22px");
    expect(parseFloat(cssVars.impVal)).toBeGreaterThanOrEqual(Math.floor(impBox!.height) - 1);
    expect(cssVars.pillTop).toBeGreaterThanOrEqual(22 + impBox!.height + 10);
  });
});

test.describe("visitor root and expected 401 handling", () => {
  test.use({ persona: "visitor" });

  test("6. visitor / loads cleanly even with expected 401 on /auth/me", async ({ page, consoleApp }) => {
    await consoleApp.gotoApex("/");
    await expect(page.getByRole("heading", { level: 1 })).toBeVisible();
    await expect(page.getByRole("link", { name: /Explore the harbors/i })).toBeVisible();
    expect(consoleApp.unhandledApiRequests).toEqual([]);
    expect(consoleApp.pageErrors).toEqual([]);
    expect(consoleApp.consoleErrors).toEqual([]);
  });
});

test("7. super /console/tracker, /console/compliance and admin /provincetown/console/harbor load cleanly", async ({
  page,
  consoleApp,
}) => {
  test.setTimeout(90_000);
  consoleApp.setPersona("super");

  await consoleApp.gotoApex("/console/tracker");
  await expect(page.getByRole("heading", { level: 1, name: "Tracker" })).toBeVisible();
  await expect(page.getByText("#834", { exact: true })).toBeVisible();
  await expect(page.getByRole("link", { name: "Console V2" })).toBeVisible();

  await consoleApp.gotoApex("/console/compliance");
  await expect(page.getByRole("heading", { level: 1, name: "Compliance" })).toBeVisible();
  await expect(page.getByText("Everything is current.")).toBeVisible();

  consoleApp.setPersona("admin");
  const depthSurveyDone = page.waitForResponse((res) => res.url().includes("/admin/depth-survey"));
  const sonarSurveyDone = page.waitForResponse((res) => res.url().includes("/admin/sonar-survey") && !res.url().includes("/job"));
  const eelgrassDone = page.waitForResponse((res) => res.url().includes("/admin/survey-layer/eelgrass"));
  await consoleApp.gotoTown("/console/harbor");
  await expect(page.getByRole("heading", { level: 1, name: "Manage harbor" })).toBeVisible();
  await Promise.all([depthSurveyDone, sonarSurveyDone, eelgrassDone]);
  const editorMap = page.getByRole("region", { name: "Harbor editor map" });
  await expect(editorMap.locator(".maplibregl-canvas")).toBeVisible();
  await expect(editorMap.locator(".map-basemap-toggle")).toBeAttached();
});
