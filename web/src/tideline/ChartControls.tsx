import type { ReactNode } from "react";

export interface ChartControlsProps {
  failed?: boolean;
  bottomLeftSlot?: ReactNode;
}

/**
 * Depth 1 Clear glass overlay alerts and bottom-left controls for the public chart.
 */
export function ChartControls({ failed = false, bottomLeftSlot }: ChartControlsProps) {
  if (!failed && !bottomLeftSlot) return null;

  return (
    <div data-chart-controls="true" className="tideline-type pointer-events-none absolute inset-0 z-10">
      {failed && (
        <p
          role="alert"
          data-chart-alert="true"
          className="tideline-glass-place pointer-events-auto absolute top-20 left-3 z-10 max-w-[calc(100vw-4.5rem)] rounded-2xl px-4 py-3 text-sm font-medium text-[#A8146A]"
        >
          Could not load the towns. Reload the page to try again.
        </p>
      )}

      {bottomLeftSlot && (
        <div className="pointer-events-none absolute bottom-6 left-4 z-10 flex max-w-[calc(100vw-2rem)] items-center gap-2.5">
          {bottomLeftSlot}
        </div>
      )}
    </div>
  );
}
