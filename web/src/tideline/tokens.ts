import { townColors } from "./town";

/**
 * Tideline color and glass material tokens matching tideline.css and brief.md.
 */
export const TIDELINE_COLORS = {
  ...townColors,
  shoal: "#D2E4EB",
  deep: "#F6F9F9",
  land: "#E8EAE4",
} as const;

export type TidelineColorName = keyof typeof TIDELINE_COLORS;
export type TidelineColorHex = (typeof TIDELINE_COLORS)[TidelineColorName];

/**
 * Depth material specifications for the four Tideline layers over the chart.
 */
export const TIDELINE_MATERIALS = {
  chart: {
    depth: 0,
    label: "Chart",
    surfaceClass: null,
    veilClass: null,
    blurPx: 0,
    saturation: 1,
    surfaceOpacity: 0,
    veilOpacity: 0,
    chartInteractive: true,
  },
  place: {
    depth: 1,
    label: "Clear glass",
    surfaceClass: "tideline-glass-place",
    veilClass: null,
    blurPx: 26,
    saturation: 1.7,
    surfaceOpacity: 0.66,
    veilOpacity: 0,
    chartInteractive: true,
  },
  task: {
    depth: 2,
    label: "Frosted glass",
    surfaceClass: "tideline-glass-task",
    veilClass: "tideline-veil-task",
    blurPx: 10,
    saturation: 0.75,
    surfaceOpacity: 0.86,
    veilOpacity: 0.34,
    chartInteractive: false,
  },
  desk: {
    depth: 3,
    label: "Frozen",
    surfaceClass: "tideline-glass-desk",
    veilClass: "tideline-veil-desk",
    blurPx: 26,
    veilBlurPx: 14,
    saturation: 0.85,
    surfaceOpacity: 0.92,
    veilOpacity: 0.45,
    chartInteractive: false,
  },
} as const;

export type TidelineMaterialDepth = keyof typeof TIDELINE_MATERIALS;

const HEX_COLOR_RE = /^#[0-9A-Fa-f]{6}$/;

function parseHexChannels(hex: string): readonly [number, number, number] {
  if (!HEX_COLOR_RE.test(hex)) {
    throw new Error(`Expected 6-digit hex color, got "${hex}"`);
  }
  const value = Number.parseInt(hex.slice(1), 16);
  return [(value >> 16) & 255, (value >> 8) & 255, value & 255] as const;
}

function relativeLuminance(hex: string): number {
  const [r, g, b] = parseHexChannels(hex).map((channel) => {
    const srgb = channel / 255;
    return srgb <= 0.04045 ? srgb / 12.92 : ((srgb + 0.055) / 1.055) ** 2.4;
  });
  return 0.2126 * r + 0.7152 * g + 0.0722 * b;
}

/**
 * Compute the WCAG 2.2 contrast ratio between two 6-digit hex colors.
 */
export function contrastRatio(hexA: string, hexB: string): number {
  const luminanceA = relativeLuminance(hexA);
  const luminanceB = relativeLuminance(hexB);
  const lighter = Math.max(luminanceA, luminanceB);
  const darker = Math.min(luminanceA, luminanceB);
  return (lighter + 0.05) / (darker + 0.05);
}

/**
 * Blend a translucent foreground hex color over an opaque background hex color.
 */
export function compositeOver(
  foregroundHex: string,
  alpha: number,
  backgroundHex: string,
): string {
  if (alpha < 0 || alpha > 1 || Number.isNaN(alpha)) {
    throw new Error(`Expected alpha in [0, 1], got ${alpha}`);
  }
  const fg = parseHexChannels(foregroundHex);
  const bg = parseHexChannels(backgroundHex);
  const blended = fg.map((channel, index) =>
    Math.round(channel * alpha + bg[index] * (1 - alpha)),
  );
  return `#${blended.map((c) => c.toString(16).padStart(2, "0")).join("").toUpperCase()}`;
}
