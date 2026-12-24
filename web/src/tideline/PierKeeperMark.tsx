import { TIDELINE_COLORS } from "./tokens";

export interface PierKeeperMarkProps {
  className?: string;
  markClassName?: string;
  label?: string;
  showLabel?: boolean;
}

/**
 * The shapes of the keeper: a dock cleat for the body and a striped mooring ball for the head.
 * The stripe is a gap, so the surface behind the mark shows through it.
 * `web/public/favicon.svg` and `backend/internal/webui/ogimage.go` draw the same cleat.
 */
export const KEEPER_CLEAT_PATH =
  "M5 31.5C17 33.2 47 33.2 59 31.5C63.5 31 65 36 61 37.7C55 40.1 49 40.3 46.5 44C44.2 47.4 47 54.5 53 59.5H39.5C39 51.5 36.5 48.5 32 48.5S25 51.5 24.5 59.5H11C17 54.5 19.8 47.4 17.5 44C15 40.3 9 40.1 3 37.7C-1 36 0.5 31 5 31.5Z";
export const KEEPER_BALL_PATH =
  "M19.45 12.6A13 13 0 0 1 44.55 12.6Q32 15.6 19.45 12.6ZM19.03 16.9Q32 19.9 44.97 16.9A13 13 0 0 1 19.03 16.9Z";

/**
 * Render the PierKeeper keeper mark with an optional text label. Use it on light surfaces.
 */
export function PierKeeperMark({
  className,
  markClassName,
  label,
  showLabel = false,
}: PierKeeperMarkProps) {
  const labelText = label ?? (showLabel ? "PierKeeper" : undefined);
  const svgClassName = markClassName ?? (!labelText && className ? className : "h-8 w-8 shrink-0");

  const svg = (
    <svg
      xmlns="http://www.w3.org/2000/svg"
      viewBox="0 0 64 64"
      width="64"
      height="64"
      aria-hidden="true"
      focusable="false"
      className={svgClassName}
    >
      <path fill={TIDELINE_COLORS.abyss} d={KEEPER_CLEAT_PATH} />
      <path fill={TIDELINE_COLORS.magenta} d={KEEPER_BALL_PATH} />
    </svg>
  );

  if (!labelText) return svg;

  return (
    <span className={`inline-flex items-center gap-2.5 ${className ?? ""}`}>
      {svg}
      <span className="text-sm font-semibold tracking-tight text-tideline-abyss">
        {labelText}
      </span>
    </span>
  );
}
