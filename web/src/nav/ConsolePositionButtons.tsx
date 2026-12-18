import { useState } from "react";
import { PositionIcon } from "./ConsoleGrip";
import {
  CONSOLE_POSITIONS,
  CONSOLE_POSITION_LABELS,
  useConsole,
  type ConsolePosition,
} from "./consoleState";

/**
 * One-click Console position buttons at the top right of the top bar (#843).
 * Visor, Left side and Right side show one record, so they stay disabled until a record is selected.
 */
export function ConsolePositionButtons({ className = "" }: { className?: string }) {
  const { enabled, position, canUseDetailPosition, requestPosition } = useConsole();
  const [announcement, setAnnouncement] = useState("");
  if (!enabled) return null;

  const choose = (next: ConsolePosition) => {
    requestPosition(next);
    setAnnouncement(`Console ${CONSOLE_POSITION_LABELS[next]}.`);
  };

  return (
    <div
      role="group"
      aria-label="Console position"
      data-console-position-buttons="true"
      className={`items-center gap-0.5 rounded-full border border-tideline-slate/10 bg-tideline-slate/[0.07] p-[3px] ${className}`}
    >
      {CONSOLE_POSITIONS.map((pos) => {
        // Never gray out a position (#843). Without a record, a compact position lists the records in view.
        const disabled = !canUseDetailPosition;
        const active = position === pos;
        const label = CONSOLE_POSITION_LABELS[pos];
        return (
          <button
            key={pos}
            type="button"
            aria-label={label}
            aria-pressed={active}
            disabled={disabled}
            title={disabled ? `${label}: select a record first` : label}
            onClick={() => choose(pos)}
            className={`inline-flex h-[33px] w-[38px] items-center justify-center rounded-full border border-transparent focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta ${
              active
                ? "bg-tideline-abyss text-tideline-paper"
                : disabled
                  ? "cursor-not-allowed text-tideline-muted opacity-45"
                  : "text-tideline-slate hover:bg-white hover:text-tideline-abyss"
            }`}
          >
            <PositionIcon position={pos} size={21} />
          </button>
        );
      })}
      <span role="status" aria-live="polite" className="sr-only">
        {announcement}
      </span>
    </div>
  );
}
