import { expect, test } from "./fixtures";
import {
  clickChartCoord,
  emulateAccessibilityMedia,
  getBreadcrumb,
  getConsoleLocators,
  getMooringScreenPoint,
  getPositionControl,
  getPrimaryChartCanvas,
  hitsConsoleAt,
  measureMooringCentroid,
  openPositionChooser,
  probeConsoleGeometry,
  selectConsolePosition,
  waitForChartReady,
  wcagContrastRatio,
} from "./helpers";
import { IDS, MOORING_COORDS } from "./mockData";

test.describe("F2 Tier 1: 5-Position Console Geometry, Materials & Accessibility", () => {
  test("[Tier 1] F2-T1-01 Desktop 1440x900 geometry bands across all 5 positions", async ({
    page,
    consoleApp,
  }) => {
    await consoleApp.gotoTown("/");
    await waitForChartReady(page);
    await clickChartCoord(page, MOORING_COORDS[IDS.mooring114]);

    const { shell } = getConsoleLocators(page);
    await expect(shell).toHaveAttribute("data-console-position", "visor");

    const visorGeo = await probeConsoleGeometry(page);
    expect(visorGeo.centerBottomRatio).toBeGreaterThanOrEqual(0.18);
    expect(visorGeo.centerBottomRatio).toBeLessThanOrEqual(0.34);
    expect(await hitsConsoleAt(page, 720, 178)).toBe(true);
    expect(await hitsConsoleAt(page, 720, 340)).toBe(false);

    await selectConsolePosition(page, "Half down");
    const halfGeo = await probeConsoleGeometry(page);
    expect(halfGeo.centerBottomRatio).toBeGreaterThanOrEqual(0.44);
    expect(halfGeo.centerBottomRatio).toBeLessThanOrEqual(0.56);
    expect(await hitsConsoleAt(page, 720, 380)).toBe(true);
    expect(await hitsConsoleAt(page, 747, 490)).toBe(false);
    expect(await hitsConsoleAt(page, 851, 562)).toBe(false);

    await selectConsolePosition(page, "Full down");
    const fullGeo = await probeConsoleGeometry(page);
    expect(fullGeo.centerBottomRatio).toBeGreaterThanOrEqual(0.92);
    expect(await hitsConsoleAt(page, 720, 820)).toBe(true);
    const canvasFull = await getPrimaryChartCanvas(page).boundingBox();
    expect(canvasFull).toEqual({ x: 0, y: 0, width: 1440, height: 900 });

    await selectConsolePosition(page, "Left side");
    const leftGeo = await probeConsoleGeometry(page);
    expect(leftGeo.drawerRightRatio).toBeGreaterThanOrEqual(0.28);
    expect(leftGeo.drawerRightRatio).toBeLessThanOrEqual(0.38);
    expect(await hitsConsoleAt(page, 361, 162)).toBe(true);
    expect(await hitsConsoleAt(page, 180, 700)).toBe(true);
    expect(await hitsConsoleAt(page, 747, 490)).toBe(false);
    expect(leftGeo.pillBox).not.toBeNull();
    expect(leftGeo.pillBox!.y).toBeLessThan(80);

    await selectConsolePosition(page, "Retracted");
    const retGeo = await probeConsoleGeometry(page);
    expect(retGeo.pillBox).not.toBeNull();
    expect(retGeo.pillBox!.height).toBeLessThanOrEqual(96);
    expect(await hitsConsoleAt(page, 720, 178)).toBe(false);
    expect(await hitsConsoleAt(page, 747, 490)).toBe(false);
  });

  test.describe("phone 390x844 geometry bands", () => {
    test.use({ viewport: { width: 390, height: 844 }, hasTouch: true });

    test("[Tier 1] F2-T1-02 Phone 390x844 geometry bands across all 5 positions and >= 60px exposed Left side strip", async ({
      page,
      consoleApp,
    }) => {
      await consoleApp.gotoTown("/");
      await waitForChartReady(page);
      const pt115 = await getMooringScreenPoint(page, MOORING_COORDS[IDS.mooring115]);
      await page.touchscreen.tap(pt115.x, pt115.y);

      const { shell } = getConsoleLocators(page);
      await expect(shell).toHaveAttribute("data-console-position", "visor");
      const visorGeo = await probeConsoleGeometry(page);
      expect(visorGeo.centerBottomRatio).toBeGreaterThanOrEqual(0.18);
      expect(visorGeo.centerBottomRatio).toBeLessThanOrEqual(0.35);
      expect(await hitsConsoleAt(page, 195, 150)).toBe(true);
      expect(await hitsConsoleAt(page, 195, 320)).toBe(false);
      expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);

      await selectConsolePosition(page, "Half down");
      const halfGeo = await probeConsoleGeometry(page);
      expect(halfGeo.centerBottomRatio).toBeGreaterThanOrEqual(0.44);
      expect(halfGeo.centerBottomRatio).toBeLessThanOrEqual(0.57);
      expect(await hitsConsoleAt(page, 195, 340)).toBe(true);
      expect(await hitsConsoleAt(page, 330, 488)).toBe(false);
      expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);

      await selectConsolePosition(page, "Full down");
      const fullGeo = await probeConsoleGeometry(page);
      expect(fullGeo.centerBottomRatio).toBeGreaterThanOrEqual(0.92);
      const canvasFull = await getPrimaryChartCanvas(page).boundingBox();
      expect(canvasFull).toEqual({ x: 0, y: 0, width: 390, height: 844 });
      expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);

      await selectConsolePosition(page, "Left side");
      const leftGeo = await probeConsoleGeometry(page);
      expect(leftGeo.drawerRightPx).toBeGreaterThanOrEqual(240);
      expect(leftGeo.drawerRightPx).toBeLessThanOrEqual(328);
      expect(390 - leftGeo.drawerRightPx).toBeGreaterThanOrEqual(60);
      expect(await hitsConsoleAt(page, 330, 488)).toBe(false);
      expect(await hitsConsoleAt(page, 326, 534)).toBe(false);
      expect(leftGeo.pillBox).not.toBeNull();
      expect(leftGeo.pillBox!.y).toBeLessThan(80);
      expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);

      await selectConsolePosition(page, "Retracted");
      expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
    });
  });

  test("[Tier 1] F2-T1-03 Single-record detail focus (Visor, Left side) vs full Console interface (Half down, Full down)", async ({
    page,
    consoleApp,
  }) => {
    await consoleApp.gotoTown("/");
    await waitForChartReady(page);
    await clickChartCoord(page, MOORING_COORDS[IDS.mooring114]);

    const { shell } = getConsoleLocators(page);
    const sidebar = page.locator("aside#admin-sidebar");

    await expect(shell).toHaveAttribute("data-console-position", "visor");
    await expect(shell).toContainText("M-114");
    await expect(shell).toContainText(/Available/i);
    if ((await sidebar.count()) > 0) {
      await expect(sidebar).toBeHidden();
    }

    await selectConsolePosition(page, "Left side");
    await expect(shell).toContainText("M-114");
    await expect(shell).toContainText(/Set in service|Mooring/i);
    if ((await sidebar.count()) > 0) {
      await expect(sidebar).toBeHidden();
    }

    for (const pos of ["Half down", "Full down"] as const) {
      await selectConsolePosition(page, pos);
      await expect(sidebar).toBeVisible();
      await expect(sidebar.getByRole("link", { name: "Moorings", exact: true })).toBeVisible();
      await expect(sidebar.getByRole("link", { name: "People", exact: true })).toBeVisible();
      await expect(sidebar.getByRole("link", { name: "Vessels", exact: true })).toBeVisible();
      await expect(page.getByRole("link", { name: "+ Issue a permit" })).toBeVisible();
      await expect(page.getByRole("link", { name: "+ Sell a Product" })).toBeVisible();
      await expect(page.getByRole("button", { name: "Universal search" })).toBeVisible();
    }
  });

  test("[Tier 1] F2-T1-04 Smooth extension/retraction CSS transition in default motion mode", async ({
    page,
    consoleApp,
  }) => {
    await consoleApp.gotoTown("/");
    await waitForChartReady(page);
    await clickChartCoord(page, MOORING_COORDS[IDS.mooring114]);

    const { shell, pill } = getConsoleLocators(page);
    await expect(shell).toHaveAttribute("data-console-position", "visor");

    const pillBox = await pill.boundingBox();
    expect(pillBox).not.toBeNull();
    const viewport = page.viewportSize() ?? { width: 1440, height: 900 };

    let transitionInfo = {
      foundPanel: false,
      maxGeoMs: 0,
      matchedProps: [] as string[],
    };
    await expect
      .poll(
        async () => {
          transitionInfo = await shell.evaluate(
            (root, { pillBottom, vw, vh }) => {
              const geoPropRe =
                /(^|\b)(height|max-height|width|max-width|transform|translate|top|bottom|left|right|inset|inset-block|inset-inline|clip-path|all)(\b|$)/i;
              const parseDurationMs = (raw: string): number => {
                const trimmed = raw.trim();
                const val = parseFloat(trimmed);
                if (!Number.isFinite(val)) return 0;
                return trimmed.endsWith("ms") ? val : val * 1000;
              };

              const INLINE_MAP_SCOPE =
                'main, [data-sheet-card="1"], [data-resident-sheet="1"], [aria-label="Harbor editor map"]';
              const x = Math.round(vw / 2);
              let panelHit: HTMLElement | null = null;
              for (let y = Math.ceil(pillBottom) + 8; y < Math.min(vh - 20, Math.ceil(pillBottom) + 220); y += 8) {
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

              const candidates = new Set<Element>([root]);
              let cur: Element | null = panelHit;
              while (cur) {
                const rect = cur.getBoundingClientRect();
                if (
                  rect.width >= 300 &&
                  rect.height >= 80 &&
                  !cur.closest('[data-console-pill="true"]') &&
                  !cur.closest('[data-console-grip="true"]')
                ) {
                  candidates.add(cur);
                }
                if (cur === root) break;
                cur = cur.parentElement;
              }

              let maxGeoMs = 0;
              const matchedProps: string[] = [];
              for (const el of candidates) {
                const cs = getComputedStyle(el);
                const props = cs.transitionProperty.split(",").map((s) => s.trim());
                const durs = cs.transitionDuration.split(",").map(parseDurationMs);
                if (durs.length === 0) continue;
                for (let i = 0; i < props.length; i++) {
                  const prop = props[i];
                  const ms = durs[i % durs.length];
                  if (geoPropRe.test(prop) && ms > 0) {
                    matchedProps.push(prop);
                    if (ms > maxGeoMs) maxGeoMs = ms;
                  }
                }
              }

              return { foundPanel: Boolean(panelHit), maxGeoMs, matchedProps };
            },
            { pillBottom: pillBox!.y + pillBox!.height, vw: viewport.width, vh: viewport.height },
          );
          return transitionInfo.foundPanel;
        },
        { timeout: 5_000 },
      )
      .toBe(true);
    expect(transitionInfo.matchedProps.length).toBeGreaterThan(0);
    expect(transitionInfo.maxGeoMs).toBeGreaterThan(0);

    await selectConsolePosition(page, "Half down");
    await page.waitForTimeout(380);
    const halfGeo = await probeConsoleGeometry(page);
    expect(halfGeo.centerBottomRatio).toBeGreaterThanOrEqual(0.44);
    expect(halfGeo.centerBottomRatio).toBeLessThanOrEqual(0.56);

    await selectConsolePosition(page, "Full down");
    await page.waitForTimeout(380);
    const fullGeo = await probeConsoleGeometry(page);
    expect(fullGeo.centerBottomRatio).toBeGreaterThanOrEqual(0.92);

    await selectConsolePosition(page, "Retracted");
    await page.waitForTimeout(380);
    expect(await hitsConsoleAt(page, 720, 340)).toBe(false);
  });

  test("[Tier 1] F2-T1-05 Tideline frosted glass pill vs non-nested opaque #FBFCFB cards and popovers", async ({
    page,
    consoleApp,
  }) => {
    await consoleApp.gotoTown("/");
    await waitForChartReady(page);
    await clickChartCoord(page, MOORING_COORDS[IDS.mooring114]);
    await selectConsolePosition(page, "Half down");

    const { pill, shell } = getConsoleLocators(page);
    const pillCss = await pill.evaluate((el) => {
      const cs = getComputedStyle(el);
      return { bg: cs.backgroundColor, blur: cs.backdropFilter };
    });
    expect(pillCss.bg).toContain("rgba(251, 252, 251");
    expect(pillCss.blur).toContain("blur(");

    await openPositionChooser(page);
    const halfOption = getPositionControl(page, "Half down");
    await expect(halfOption).toBeVisible();
    const chooserSurface = await halfOption.evaluate((optionEl) => {
      const semanticContainer = optionEl.closest<HTMLElement>(
        '[role="menu"], [role="listbox"], [role="radiogroup"], [role="dialog"]',
      );
      let node: HTMLElement | null = semanticContainer ?? optionEl.parentElement;
      while (node && node !== document.body) {
        if (node.matches('[data-console-pill="true"], [data-console-shell="true"]')) {
          break;
        }
        const cs = getComputedStyle(node);
        if (cs.backgroundColor && cs.backgroundColor !== "rgba(0, 0, 0, 0)" && cs.backgroundColor !== "transparent") {
          return { bg: cs.backgroundColor, blur: cs.backdropFilter };
        }
        node = node.parentElement;
      }
      if (semanticContainer) {
        const cs = getComputedStyle(semanticContainer);
        return { bg: cs.backgroundColor, blur: cs.backdropFilter };
      }
      return null;
    });
    expect(chooserSurface).not.toBeNull();
    expect(chooserSurface!.bg).toBe("rgb(251, 252, 251)");
    expect(chooserSurface!.blur).toBe("none");
    await page.keyboard.press("Escape");

    await page.getByRole("button", { name: /Notifications/i }).click();
    const bellRegion = page.getByRole("region", { name: "Harbor action items" });
    await expect(bellRegion).toBeVisible();
    const bellCss = await bellRegion.evaluate((el) => {
      const cs = getComputedStyle(el);
      return { bg: cs.backgroundColor, blur: cs.backdropFilter };
    });
    expect(bellCss.bg).toBe("rgb(251, 252, 251)");
    expect(bellCss.blur).toBe("none");
    await page.keyboard.press("Escape");

    const cardCss = await shell.evaluate((root) => {
      const candidates = Array.from(
        root.querySelectorAll<HTMLElement>(
          'main header[aria-label], main section[aria-labelledby] > div, main [role="note"], main article, main [role="region"]',
        ),
      );
      for (const el of candidates) {
        if (el.closest('[data-console-pill="true"]')) continue;
        const rect = el.getBoundingClientRect();
        if (rect.width < 100 || rect.height < 40) continue;
        const cs = getComputedStyle(el);
        if (cs.backgroundColor === "rgb(251, 252, 251)") {
          return { bg: cs.backgroundColor, blur: cs.backdropFilter };
        }
      }
      return null;
    });
    expect(cardCss).not.toBeNull();
    expect(cardCss!.bg).toBe("rgb(251, 252, 251)");
    expect(cardCss!.blur).toBe("none");
  });

  test.describe("reduced motion and reduced transparency emulation", () => {
    test.use({ reducedMotion: "reduce", reducedTransparency: "reduce" });

    test("[Tier 1] F2-T1-06 Reduced motion and reduced transparency via CDP enforce solid #FBFCFB and zero transitions", async ({
      page,
      consoleApp,
    }) => {
      await consoleApp.gotoTown("/");
      await waitForChartReady(page);
      await clickChartCoord(page, MOORING_COORDS[IDS.mooring114]);

      const { shell, pill, grip } = getConsoleLocators(page);
      await expect(shell).toHaveAttribute("data-console-position", "visor");

      const checkReduced = async (loc: ReturnType<typeof page.locator>) =>
        loc.evaluate((el) => {
          const cs = getComputedStyle(el);
          return {
            bg: cs.backgroundColor,
            border: cs.borderColor,
            blur: cs.backdropFilter,
            duration: cs.transitionDuration,
            anim: cs.animationName,
          };
        });

      const inspectPanelSurface = async () => {
        const pillBox = await pill.boundingBox();
        expect(pillBox).not.toBeNull();
        const viewport = page.viewportSize() ?? { width: 1440, height: 900 };
        return shell.evaluate(
          (root, { pillBottom, vw, vh }) => {
            const parseMaxDurationMs = (raw: string): number => {
              let maxMs = 0;
              for (const part of raw.split(",")) {
                const t = part.trim();
                const val = parseFloat(t);
                if (!Number.isFinite(val)) continue;
                const ms = t.endsWith("ms") ? val : val * 1000;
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

            let surfaceBg = "";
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
                  surfaceBg = cs.backgroundColor;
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
            return { bg: surfaceBg, anyBlur, maxDurationMs, anyAnim };
          },
          { pillBottom: pillBox!.y + pillBox!.height, vw: viewport.width, vh: viewport.height },
        );
      };

      const pillStyles = await checkReduced(pill);
      expect(pillStyles.bg).toBe("rgb(251, 252, 251)");
      expect(pillStyles.border).toBe("rgb(217, 224, 224)");
      expect(pillStyles.blur).toBe("none");
      expect(pillStyles.duration).toBe("0s");
      expect(pillStyles.anim).toBe("none");

      const gripStyles = await checkReduced(grip);
      expect(gripStyles.duration).toBe("0s");
      expect(gripStyles.anim).toBe("none");

      const visorPanel = await inspectPanelSurface();
      expect(visorPanel).not.toBeNull();
      expect(["rgb(251, 252, 251)", "rgb(237, 240, 239)"]).toContain(visorPanel!.bg);
      expect(visorPanel!.anyBlur).toBe(false);
      expect(visorPanel!.maxDurationMs).toBe(0);
      expect(visorPanel!.anyAnim).toBe(false);

      await openPositionChooser(page);
      const halfControl = getPositionControl(page, "Half down");
      await expect(halfControl).toBeVisible();
      const t0 = Date.now();
      await halfControl.click();
      await expect(shell).toHaveAttribute("data-console-position", "half");
      const elapsed = Date.now() - t0;
      expect(elapsed).toBeLessThan(2000);
      const halfGeo = await probeConsoleGeometry(page);
      expect(halfGeo.centerBottomRatio).toBeGreaterThanOrEqual(0.44);

      const halfPanel = await inspectPanelSurface();
      expect(halfPanel).not.toBeNull();
      expect(["rgb(251, 252, 251)", "rgb(237, 240, 239)"]).toContain(halfPanel!.bg);
      expect(halfPanel!.anyBlur).toBe(false);
      expect(halfPanel!.maxDurationMs).toBe(0);
      expect(halfPanel!.anyAnim).toBe(false);

      await emulateAccessibilityMedia(page, { reducedTransparency: "no-preference" });
      const restored = await pill.evaluate((el) => {
        const cs = getComputedStyle(el);
        return {
          bg: cs.backgroundColor,
          blur: cs.backdropFilter,
          reducedMotionStillOn: window.matchMedia("(prefers-reduced-motion: reduce)").matches,
        };
      });
      expect(restored.bg).toContain("rgba(251, 252, 251");
      expect(restored.blur).toContain("blur(");
      expect(restored.reducedMotionStillOn).toBe(true);
    });
  });
});

test.describe("F2 Tier 2: Contrast, Focus Rings, Scroll, Mobile Readability & Print", () => {
  test("[Tier 2] F2-T2-01 WCAG 2.2 AA contrast (>= 4.5:1 normal / >= 3.0:1 large) across glass and opaque surfaces", async ({
    page,
    consoleApp,
  }) => {
    await consoleApp.gotoTown("/");
    await waitForChartReady(page);
    await clickChartCoord(page, MOORING_COORDS[IDS.mooring114]);

    const { shell } = getConsoleLocators(page);
    await expect(shell).toHaveAttribute("data-console-position", "visor");
    await expect(shell).toContainText("M-114");

    interface ContrastSample {
      text: string;
      fg: string;
      bg: string;
      fontSizePx: number;
      fontWeight: number;
    }

    const collectSamples = async (backdropCss: string) =>
      shell.evaluate((root, backdrop) => {
        const parseAlpha = (el: HTMLElement): number => {
          const o = parseFloat(getComputedStyle(el).opacity);
          return Number.isFinite(o) ? Math.max(0, Math.min(1, o)) : 1;
        };

        const isHiddenNode = (el: HTMLElement): boolean => {
          if (el.closest(':disabled, [aria-disabled="true"]')) return true;
          let cur: HTMLElement | null = el;
          let effectiveOpacity = 1;
          while (cur && cur !== document.documentElement) {
            const cs = getComputedStyle(cur);
            if (
              cs.display === "none" ||
              cs.visibility === "hidden" ||
              cs.clip === "rect(0px, 0px, 0px, 0px)" ||
              cs.clipPath === "inset(50%)"
            ) {
              return true;
            }
            const op = parseFloat(cs.opacity);
            if (Number.isFinite(op)) {
              effectiveOpacity *= Math.max(0, Math.min(1, op));
              if (op < 0.05 || effectiveOpacity < 0.05) return true;
            }
            const r = cur.getBoundingClientRect();
            if (r.width <= 1 && r.height <= 1 && cs.overflow === "hidden") {
              return true;
            }
            cur = cur.parentElement;
          }
          return false;
        };

        const isVisibleTextEl = (el: HTMLElement): boolean => {
          if (isHiddenNode(el)) return false;
          const text = (el.innerText ?? "").trim();
          if (!text) return false;
          const rect = el.getBoundingClientRect();
          if (rect.width < 4 || rect.height < 8) return false;
          return true;
        };

        const resolveTextTarget = (el: HTMLElement, matchText?: string): HTMLElement | null => {
          const walker = document.createTreeWalker(el, NodeFilter.SHOW_TEXT);
          let tNode = walker.nextNode();
          while (tNode) {
            const txt = (tNode.textContent ?? "").trim();
            const parent = tNode.parentElement;
            if (
              txt &&
              parent &&
              (!matchText || txt.includes(matchText)) &&
              !isHiddenNode(parent)
            ) {
              const rect = parent.getBoundingClientRect();
              if (rect.width >= 4 && rect.height >= 8) {
                return parent;
              }
            }
            tNode = walker.nextNode();
          }
          return null;
        };

        const renderChainColor = (chain: HTMLElement[], includeText: boolean): string => {
          const paintSubtree = (idx: number): HTMLCanvasElement => {
            const c = document.createElement("canvas");
            c.width = 1;
            c.height = 1;
            const g = c.getContext("2d", { willReadFrequently: true });
            if (!g) throw new Error("Unable to create 2D canvas context for color compositing");
            const node = chain[idx];
            const cs = getComputedStyle(node);
            const bg = cs.backgroundColor;
            if (bg && bg !== "transparent" && bg !== "rgba(0, 0, 0, 0)") {
              g.fillStyle = bg;
              g.fillRect(0, 0, 1, 1);
            }
            if (idx + 1 < chain.length) {
              const childCanvas = paintSubtree(idx + 1);
              g.globalAlpha = parseAlpha(chain[idx + 1]);
              g.drawImage(childCanvas, 0, 0);
              g.globalAlpha = 1;
            } else if (includeText) {
              g.fillStyle = cs.color;
              g.fillRect(0, 0, 1, 1);
            }
            return c;
          };

          let aboveOpacity = 1;
          let anc: HTMLElement | null = root.parentElement;
          while (anc && anc !== document.documentElement) {
            aboveOpacity *= parseAlpha(anc);
            anc = anc.parentElement;
          }

          const out = document.createElement("canvas");
          out.width = 1;
          out.height = 1;
          const outCtx = out.getContext("2d", { willReadFrequently: true });
          if (!outCtx) throw new Error("Unable to create 2D canvas context for color compositing");
          outCtx.fillStyle = backdrop;
          outCtx.fillRect(0, 0, 1, 1);
          const rootCanvas = paintSubtree(0);
          outCtx.globalAlpha = parseAlpha(chain[0]) * aboveOpacity;
          outCtx.drawImage(rootCanvas, 0, 0);
          const px = outCtx.getImageData(0, 0, 1, 1).data;
          return `rgb(${px[0]}, ${px[1]}, ${px[2]})`;
        };

        const sampleElement = (el: HTMLElement, matchText?: string): ContrastSample | null => {
          const target = resolveTextTarget(el, matchText);
          if (!target) return null;
          const chain: HTMLElement[] = [];
          let cur: HTMLElement | null = target;
          while (cur) {
            chain.push(cur);
            if (cur === root) break;
            cur = cur.parentElement;
          }
          chain.reverse();

          const cs = getComputedStyle(target);
          return {
            text: (target.innerText ?? "").trim().slice(0, 40),
            fg: renderChainColor(chain, true),
            bg: renderChainColor(chain, false),
            fontSizePx: parseFloat(cs.fontSize) || 14,
            fontWeight: parseInt(cs.fontWeight, 10) || 400,
          };
        };

        const gripEl = root.querySelector<HTMLElement>('[data-console-grip="true"]');
        const gripSample = gripEl && isVisibleTextEl(gripEl) ? sampleElement(gripEl, "Console") : null;

        const pillEl = root.querySelector<HTMLElement>('[data-console-pill="true"]');
        const pillControls: ContrastSample[] = [];
        if (pillEl) {
          for (const el of Array.from(pillEl.querySelectorAll<HTMLElement>("a, button"))) {
            if (el.closest('[data-console-grip="true"]')) continue;
            if (!isVisibleTextEl(el)) continue;
            const sample = sampleElement(el);
            if (!sample) continue;
            pillControls.push(sample);
            if (pillControls.length >= 6) break;
          }
        }

        const outsidePill = (el: HTMLElement) =>
          !el.closest('[data-console-pill="true"], [data-console-chart-layer="1"], [data-feedback-button="true"]');
        const sheetRoot = root.querySelector<HTMLElement>('[data-console-panel="true"]') ?? root;
        const headings = Array.from(sheetRoot.querySelectorAll<HTMLElement>('h1, h2, h3, [role="heading"]')).filter(
          (el) => outsidePill(el) && isVisibleTextEl(el),
        );
        let sheetHeadingEl: HTMLElement | null = null;
        let explicitHeading: ContrastSample | null = null;
        for (const h of headings) {
          const sample = sampleElement(h);
          if (sample) {
            sheetHeadingEl = h;
            explicitHeading = sample;
            break;
          }
        }
        let sheetHeading: ContrastSample | null = explicitHeading;
        if (!sheetHeading) {
          const candidates = Array.from(sheetRoot.querySelectorAll<HTMLElement>("a, p, span, div, dt, dd")).filter(
            (el) => outsidePill(el) && isVisibleTextEl(el) && (el.innerText ?? "").includes("M-114"),
          );
          for (let i = candidates.length - 1; i >= 0; i--) {
            const sample = sampleElement(candidates[i]);
            if (sample) {
              sheetHeadingEl = candidates[i];
              sheetHeading = sample;
              break;
            }
          }
        }

        const sheetBody: ContrastSample[] = [];
        for (const el of Array.from(sheetRoot.querySelectorAll<HTMLElement>("p, dd, dt, li, a, button"))) {
          if (!outsidePill(el) || el === sheetHeadingEl) continue;
          if (!isVisibleTextEl(el)) continue;
          const sample = sampleElement(el);
          if (!sample) continue;
          sheetBody.push(sample);
          if (sheetBody.length >= 6) break;
        }

        return { gripSample, pillControls, sheetHeading, explicitHeading, sheetBody };
      }, backdropCss);

    const assertAa = (sample: ContrastSample, label: string) => {
      const isLarge = sample.fontSizePx >= 24 || (sample.fontSizePx >= 18.66 && sample.fontWeight >= 700);
      const minRatio = isLarge ? 3.0 : 4.5;
      expect(
        wcagContrastRatio(sample.fg, sample.bg),
        `${label} ("${sample.text}") fg=${sample.fg} bg=${sample.bg} size=${sample.fontSizePx}px weight=${sample.fontWeight}`,
      ).toBeGreaterThanOrEqual(minRatio);
    };

    const visorGlass = await collectSamples("rgb(210, 228, 235)");
    expect(visorGlass.gripSample).not.toBeNull();
    assertAa(visorGlass.gripSample!, "Visor default grip");
    expect(visorGlass.pillControls.length).toBeGreaterThanOrEqual(1);
    for (const s of visorGlass.pillControls) assertAa(s, "Visor default pill control");
    expect(visorGlass.sheetHeading).not.toBeNull();
    assertAa(visorGlass.sheetHeading!, "Visor default sheet heading");
    expect(visorGlass.sheetBody.length).toBeGreaterThanOrEqual(1);
    for (const s of visorGlass.sheetBody) assertAa(s, "Visor default sheet text");

    await selectConsolePosition(page, "Half down");
    const halfGlass = await collectSamples("rgb(210, 228, 235)");
    expect(halfGlass.explicitHeading).not.toBeNull();
    assertAa(halfGlass.explicitHeading!, "Half down default heading");
    expect(halfGlass.sheetBody.length).toBeGreaterThanOrEqual(1);
    for (const s of halfGlass.sheetBody) assertAa(s, "Half down default sheet text");

    await emulateAccessibilityMedia(page, { reducedTransparency: "reduce" });
    const halfSolid = await collectSamples("rgb(251, 252, 251)");
    expect(halfSolid.gripSample).not.toBeNull();
    assertAa(halfSolid.gripSample!, "Reduced-transparency grip");
    expect(halfSolid.pillControls.length).toBeGreaterThanOrEqual(1);
    for (const s of halfSolid.pillControls) assertAa(s, "Reduced-transparency pill control");
    expect(halfSolid.explicitHeading).not.toBeNull();
    assertAa(halfSolid.explicitHeading!, "Reduced-transparency heading");
    expect(halfSolid.sheetBody.length).toBeGreaterThanOrEqual(1);
    for (const s of halfSolid.sheetBody) assertAa(s, "Reduced-transparency sheet text");
  });

  test("[Tier 2] F2-T2-02 Tideline magenta #C8197C :focus-visible focus rings across Console controls", async ({
    page,
    consoleApp,
  }) => {
    await consoleApp.gotoTown("/");
    await waitForChartReady(page);
    await clickChartCoord(page, MOORING_COORDS[IDS.mooring114]);
    await selectConsolePosition(page, "Half down");

    const assertMagentaFocusRing = async (target: ReturnType<typeof page.locator>, label: string) => {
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
    };

    const { grip } = getConsoleLocators(page);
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
    const fullOption = getPositionControl(page, "Full down");
    await expect(fullOption).toBeVisible();
    for (const key of [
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
    ]) {
      if (await fullOption.evaluate((el) => document.activeElement === el)) break;
      await page.keyboard.press(key);
    }
    await assertMagentaFocusRing(fullOption, "Position control (Full down)");
    await page.keyboard.press("Escape");

    const breadcrumbLink = getBreadcrumb(page).getByRole("link").first();
    await expect(breadcrumbLink).toBeVisible();
    for (let i = 0; i < 60; i++) {
      if (await breadcrumbLink.evaluate((el) => document.activeElement === el)) break;
      await page.keyboard.press("Tab");
    }
    if (!(await breadcrumbLink.evaluate((el) => document.activeElement === el))) {
      await grip.focus();
      for (let i = 0; i < 60; i++) {
        if (await breadcrumbLink.evaluate((el) => document.activeElement === el)) break;
        await page.keyboard.press("Shift+Tab");
      }
    }
    await assertMagentaFocusRing(breadcrumbLink, "Breadcrumb parent link");
  });

  test("[Tier 2] F2-T2-03 Internal vertical scroll containment in Half down and Left side without window scroll or chart shift", async ({
    page,
    consoleApp,
  }) => {
    await consoleApp.gotoTown(`/console/moorings/${IDS.mooring115}`);
    await waitForChartReady(page);

    const { shell, pill } = getConsoleLocators(page);
    await selectConsolePosition(page, "Half down");

    const pt114 = await getMooringScreenPoint(page, MOORING_COORDS[IDS.mooring114]);
    const beforeCentroid = await measureMooringCentroid(page, {
      centerX: pt114.x,
      centerY: pt114.y,
      kind: "available",
    });
    const pillBefore = await pill.boundingBox();

    for (const pos of ["Half down", "Left side"] as const) {
      await selectConsolePosition(page, pos);
      const scrollInfo = await shell.evaluate((root) => {
        const scrollers = Array.from(root.querySelectorAll<HTMLElement>("*")).filter(
          (el) => el.scrollHeight > el.clientHeight + 20 && /(auto|scroll)/i.test(getComputedStyle(el).overflowY),
        );
        const target = scrollers[0];
        if (!target) return null;
        const box = target.getBoundingClientRect();
        return { x: box.left + box.width / 2, y: box.top + box.height / 2 };
      });
      expect(scrollInfo).not.toBeNull();
      await page.mouse.move(scrollInfo!.x, scrollInfo!.y);
      await page.mouse.wheel(0, 600);
      await page.waitForTimeout(150);

      const postScroll = await shell.evaluate((root) => {
        const scrollers = Array.from(root.querySelectorAll<HTMLElement>("*")).filter(
          (el) => el.scrollHeight > el.clientHeight + 20 && /(auto|scroll)/i.test(getComputedStyle(el).overflowY),
        );
        return {
          windowScrollY: window.scrollY,
          innerScrollTop: scrollers[0]?.scrollTop ?? 0,
        };
      });
      expect(postScroll.innerScrollTop).toBeGreaterThan(0);
      expect(postScroll.windowScrollY).toBe(0);
    }

    const pillAfter = await pill.boundingBox();
    expect(Math.abs(pillAfter!.y - pillBefore!.y)).toBeLessThanOrEqual(1);
    const afterCentroid = await measureMooringCentroid(page, {
      centerX: pt114.x,
      centerY: pt114.y,
      kind: "available",
    });
    expect(Math.hypot(afterCentroid.x - beforeCentroid.x, afterCentroid.y - beforeCentroid.y)).toBeLessThanOrEqual(0.5);
  });

  test.describe("phone 390x844 Left side drawer readability", () => {
    test.use({ viewport: { width: 390, height: 844 }, hasTouch: true });

    test("[Tier 2] F2-T2-04 Mobile 390x844 Left side drawer text readability, zero clipping, and >= 44px targets", async ({
      page,
      consoleApp,
    }) => {
      await consoleApp.gotoTown(`/console/moorings/${IDS.mooring115}`);
      await waitForChartReady(page);
      await selectConsolePosition(page, "Left side");

      const { shell } = getConsoleLocators(page);
      await expect(shell).toContainText("M-115");
      await expect(shell).toContainText("Assigned");
      await expect(shell).toContainText("Set in service");
      await expect(shell).toContainText("42.04801, -70.18240");

      const leftGeo = await probeConsoleGeometry(page);
      expect(leftGeo.drawerRightPx).toBeGreaterThanOrEqual(240);
      expect(leftGeo.drawerRightPx).toBeLessThanOrEqual(328);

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
        const scrollerCandidates = candidates.filter((el) => /(auto|scroll)/i.test(getComputedStyle(el).overflowY));
        const pool = scrollerCandidates.length > 0 ? scrollerCandidates : candidates;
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
          return {
            label,
            found: Boolean(deepest),
            right: rect ? rect.right : 0,
          };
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

      const breadcrumb = getBreadcrumb(page);
      await expect(breadcrumb).toBeVisible();
      const breadcrumbBox = await breadcrumb.boundingBox();
      expect(breadcrumbBox).not.toBeNull();
      expect(breadcrumbBox!.width).toBeGreaterThan(0);
      expect(breadcrumbBox!.x + breadcrumbBox!.width).toBeLessThanOrEqual(Math.min(328, metrics.drawerRight + 2));

      for (const item of metrics.keyTexts) {
        expect(item.found, `Expected "${item.label}" visible inside Left side drawer`).toBe(true);
        expect(item.right, `Expected "${item.label}" not clipped past Left side drawer`).toBeLessThanOrEqual(
          metrics.drawerRight + 2,
        );
      }

      const breadcrumbLink = breadcrumb.getByRole("link").first();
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

      await openPositionChooser(page);
      const retractedControl = getPositionControl(page, "Retracted");
      await expect(retractedControl).toBeVisible();
      const retractedBox = await retractedControl.boundingBox();
      expect(retractedBox).not.toBeNull();
      expect(retractedBox!.height).toBeGreaterThanOrEqual(44);

      const gripBox = await getConsoleLocators(page).grip.boundingBox();
      expect(gripBox).not.toBeNull();
      expect(gripBox!.height).toBeGreaterThanOrEqual(44);
    });
  });

  test.describe("envBanner + impersonating across all 5 positions", () => {
    test.use({ envBanner: true, persona: "impersonating" });

    test("[Tier 2] F2-T2-05 envBanner + impersonating offsets clear top pill and Console surface across all 5 positions", async ({
      page,
      consoleApp,
    }) => {
      await consoleApp.gotoTown("/");
      await waitForChartReady(page);
      await clickChartCoord(page, MOORING_COORDS[IDS.mooring114]);

      const impBar = page.getByRole("region", { name: "Impersonation status" });
      const impBox = await impBar.boundingBox();
      expect(impBox).not.toBeNull();
      const topFloor = impBox!.y + impBox!.height;

      const { pill } = getConsoleLocators(page);
      for (const pos of ["Visor", "Half down", "Full down", "Left side", "Retracted"] as const) {
        await selectConsolePosition(page, pos);
        const pillBox = await pill.boundingBox();
        expect(pillBox).not.toBeNull();
        expect(pillBox!.y).toBeGreaterThanOrEqual(topFloor);
        await expect(page.getByRole("button", { name: "Return to my account" })).toBeVisible();
      }
    });
  });

  test("[Tier 2] F2-T2-06 Live dynamic prefers-reduced-transparency toggle while Half down / Left side is open", async ({
    page,
    consoleApp,
  }) => {
    await consoleApp.gotoTown("/");
    await waitForChartReady(page);
    await clickChartCoord(page, MOORING_COORDS[IDS.mooring115]);
    await selectConsolePosition(page, "Half down");

    const { pill, shell } = getConsoleLocators(page);
    await expect(shell).toContainText("M-115");

    await emulateAccessibilityMedia(page, { reducedTransparency: "reduce" });
    const solidStyles = await pill.evaluate((el) => {
      const cs = getComputedStyle(el);
      return { bg: cs.backgroundColor, blur: cs.backdropFilter };
    });
    expect(solidStyles.bg).toBe("rgb(251, 252, 251)");
    expect(solidStyles.blur).toBe("none");

    await selectConsolePosition(page, "Left side");
    await expect(shell).toContainText("M-115");

    await emulateAccessibilityMedia(page, { reducedTransparency: "no-preference" });
    const glassStyles = await pill.evaluate((el) => {
      const cs = getComputedStyle(el);
      return { bg: cs.backgroundColor, blur: cs.backdropFilter };
    });
    expect(glassStyles.bg).toContain("rgba(251, 252, 251");
    expect(glassStyles.blur).toContain("blur(");
    await expect(shell).toContainText("M-115");
  });

  test("[Tier 2] F2-T2-07 Customer Depth 2 sheet non-regression and CG-2554 @media print hides Console V2 chrome", async ({
    page,
    consoleApp,
  }) => {
    consoleApp.setPersona("customer");
    await consoleApp.gotoTown("/applications");
    await expect(page.locator('[data-resident-sheet="1"]')).toBeVisible();
    expect(await getConsoleLocators(page).grip.count()).toBe(0);

    consoleApp.setPersona("admin");
    await consoleApp.gotoTown(`/console/patons/${IDS.paton1}/cg-2554`);
    await waitForChartReady(page);

    const { shell, pill, grip } = getConsoleLocators(page);
    await expect(shell).toBeVisible();
    await expect(pill).toBeVisible();
    await expect(grip).toBeVisible();
    await expect(page.getByRole("heading", { level: 1, name: /CG-2554/i })).toBeVisible();

    try {
      await page.emulateMedia({ media: "print" });
      await expect(pill).toBeHidden();
      await expect(grip).toBeHidden();
      await expect(getPrimaryChartCanvas(page)).toBeHidden();
      await expect(page.getByRole("heading", { level: 1, name: /CG-2554/i })).toBeVisible();
    } finally {
      await page.emulateMedia({ media: "screen" });
    }
  });
});
