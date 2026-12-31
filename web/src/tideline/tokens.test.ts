import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { describe, expect, it } from "vitest";
import {
  TIDELINE_COLORS,
  TIDELINE_MATERIALS,
  compositeOver,
  contrastRatio,
} from "./tokens";

const CSS_PATH = resolve(import.meta.dirname, "tideline.css");
const sheet = readFileSync(CSS_PATH, "utf8");
const townCss = readFileSync(resolve(import.meta.dirname, "town.css"), "utf8");
const tidelineCss = sheet.replace('@import "./town.css";', townCss);

describe("TIDELINE_COLORS", () => {
  it("matches the 11 Tideline palette values from brief.md", () => {
    expect(TIDELINE_COLORS).toEqual({
      abyss: "#0D1B1E",
      magenta: "#C8197C",
      magentaHover: "#A8146A",
      slate: "#3F5157",
      muted: "#5F7075",
      paper: "#FBFCFB",
      fog: "#EDF0EF",
      line: "#D9E0E0",
      shoal: "#D2E4EB",
      deep: "#F6F9F9",
      land: "#E8EAE4",
    });
  });

  it("satisfies WCAG 2.2 AA contrast (>= 4.5) for required text and accent pairs", () => {
    expect(contrastRatio("#FFFFFF", TIDELINE_COLORS.magenta)).toBeGreaterThanOrEqual(4.5);
    expect(contrastRatio("#FFFFFF", TIDELINE_COLORS.magentaHover)).toBeGreaterThanOrEqual(4.5);
    expect(contrastRatio(TIDELINE_COLORS.magenta, TIDELINE_COLORS.paper)).toBeGreaterThanOrEqual(4.5);
    expect(contrastRatio(TIDELINE_COLORS.abyss, TIDELINE_COLORS.paper)).toBeGreaterThanOrEqual(4.5);
    expect(contrastRatio(TIDELINE_COLORS.abyss, TIDELINE_COLORS.fog)).toBeGreaterThanOrEqual(4.5);
    expect(contrastRatio(TIDELINE_COLORS.abyss, TIDELINE_COLORS.shoal)).toBeGreaterThanOrEqual(4.5);
    expect(contrastRatio(TIDELINE_COLORS.abyss, TIDELINE_COLORS.land)).toBeGreaterThanOrEqual(4.5);
    expect(contrastRatio(TIDELINE_COLORS.abyss, TIDELINE_COLORS.deep)).toBeGreaterThanOrEqual(4.5);
    expect(contrastRatio(TIDELINE_COLORS.slate, TIDELINE_COLORS.paper)).toBeGreaterThanOrEqual(4.5);
    expect(contrastRatio(TIDELINE_COLORS.muted, TIDELINE_COLORS.paper)).toBeGreaterThanOrEqual(4.5);
  });

  it("preserves WCAG 2.2 AA contrast on glass materials over chart surfaces", () => {
    const placeOverShoal = compositeOver(
      TIDELINE_COLORS.paper,
      TIDELINE_MATERIALS.place.surfaceOpacity,
      TIDELINE_COLORS.shoal,
    );
    const placeOverLand = compositeOver(
      TIDELINE_COLORS.paper,
      TIDELINE_MATERIALS.place.surfaceOpacity,
      TIDELINE_COLORS.land,
    );
    expect(contrastRatio(TIDELINE_COLORS.abyss, placeOverShoal)).toBeGreaterThanOrEqual(4.5);
    expect(contrastRatio(TIDELINE_COLORS.slate, placeOverShoal)).toBeGreaterThanOrEqual(4.5);
    expect(contrastRatio(TIDELINE_COLORS.abyss, placeOverLand)).toBeGreaterThanOrEqual(4.5);
    expect(contrastRatio(TIDELINE_COLORS.slate, placeOverLand)).toBeGreaterThanOrEqual(4.5);

    const taskOverDarkMark = compositeOver(
      TIDELINE_COLORS.paper,
      TIDELINE_MATERIALS.task.surfaceOpacity,
      TIDELINE_COLORS.abyss,
    );
    expect(contrastRatio(TIDELINE_COLORS.abyss, taskOverDarkMark)).toBeGreaterThanOrEqual(4.5);
    expect(contrastRatio(TIDELINE_COLORS.slate, taskOverDarkMark)).toBeGreaterThanOrEqual(4.5);

    const deskOverDarkMark = compositeOver(
      TIDELINE_COLORS.paper,
      TIDELINE_MATERIALS.desk.surfaceOpacity,
      TIDELINE_COLORS.abyss,
    );
    expect(contrastRatio(TIDELINE_COLORS.abyss, deskOverDarkMark)).toBeGreaterThanOrEqual(4.5);
    expect(contrastRatio(TIDELINE_COLORS.slate, deskOverDarkMark)).toBeGreaterThanOrEqual(4.5);
  });

  it("rejects invalid hex values and alpha values", () => {
    expect(() => contrastRatio("0D1B1E", TIDELINE_COLORS.paper)).toThrow();
    expect(() => compositeOver(TIDELINE_COLORS.paper, 1.2, TIDELINE_COLORS.shoal)).toThrow();
  });
});

describe("TIDELINE_MATERIALS", () => {
  it("defines the four depth specifications matching brief.md", () => {
    expect(TIDELINE_MATERIALS.chart).toMatchObject({
      depth: 0,
      surfaceClass: null,
      blurPx: 0,
      chartInteractive: true,
    });
    expect(TIDELINE_MATERIALS.place).toMatchObject({
      depth: 1,
      surfaceClass: "tideline-glass-place",
      blurPx: 26,
      saturation: 1.7,
      surfaceOpacity: 0.66,
      chartInteractive: true,
    });
    expect(TIDELINE_MATERIALS.task).toMatchObject({
      depth: 2,
      surfaceClass: "tideline-glass-task",
      veilClass: "tideline-veil-task",
      blurPx: 10,
      veilOpacity: 0.34,
      chartInteractive: false,
    });
    expect(TIDELINE_MATERIALS.desk).toMatchObject({
      depth: 3,
      surfaceClass: "tideline-glass-desk",
      veilClass: "tideline-veil-desk",
      blurPx: 26,
      veilBlurPx: 14,
      saturation: 0.85,
      veilOpacity: 0.45,
      chartInteractive: false,
    });
  });
});

describe("tideline.css", () => {
  it("loads the generated Town theme before the chart-specific colors", () => {
    expect(sheet).toContain('@import "./town.css";');
    expect(sheet).not.toMatch(/--color-tideline-(abyss|magenta|paper):/);
    expect(townCss).toContain("@theme {");
  });

  it("declares every --color-tideline-* token inside @theme", () => {
    const expectedTokens: ReadonlyArray<[string, string]> = [
      ["--color-tideline-abyss", TIDELINE_COLORS.abyss],
      ["--color-tideline-magenta", TIDELINE_COLORS.magenta],
      ["--color-tideline-magenta-hover", TIDELINE_COLORS.magentaHover],
      ["--color-tideline-slate", TIDELINE_COLORS.slate],
      ["--color-tideline-muted", TIDELINE_COLORS.muted],
      ["--color-tideline-paper", TIDELINE_COLORS.paper],
      ["--color-tideline-fog", TIDELINE_COLORS.fog],
      ["--color-tideline-line", TIDELINE_COLORS.line],
      ["--color-tideline-shoal", TIDELINE_COLORS.shoal],
      ["--color-tideline-deep", TIDELINE_COLORS.deep],
      ["--color-tideline-land", TIDELINE_COLORS.land],
    ];

    expect(tidelineCss).toContain("@theme");
    for (const [token, hex] of expectedTokens) {
      expect(tidelineCss).toContain(`${token}: ${hex};`);
    }
  });

  it("defines scoped surface and glass material classes plus reduced-transparency and reduced-motion rules", () => {
    expect(tidelineCss).toContain(".tideline-surface");
    expect(tidelineCss).toContain(".tideline-glass-place");
    expect(tidelineCss).toContain(".tideline-glass-task");
    expect(tidelineCss).toContain(".tideline-veil-task");
    expect(tidelineCss).toContain(".tideline-glass-desk");
    expect(tidelineCss).toContain(".tideline-veil-desk");
    expect(tidelineCss).toContain("rgba(251, 252, 251, 0.45)");
    expect(tidelineCss).toContain("blur(14px) saturate(0.85)");
    expect(tidelineCss).toContain("@supports not (backdrop-filter: blur(1px))");
    expect(tidelineCss).toContain("@media (prefers-reduced-transparency: reduce)");
    expect(tidelineCss).toContain("@media (prefers-reduced-motion: reduce)");
  });

  it("does not alter global body or legacy selectors", () => {
    expect(tidelineCss).not.toMatch(/(?:^|\n)\s*body\b/);
    expect(tidelineCss).not.toMatch(/(?:^|\n)\s*html\b/);
    expect(tidelineCss).not.toMatch(/(?:^|\n)\s*:root\b/);
  });
});
