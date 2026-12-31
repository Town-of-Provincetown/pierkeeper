import mark from "./keeper.svg?no-inline";
import wordmark from "./wordmark.svg?no-inline";

/** Decorative when paired with a town name or used as a fallback for its logo. */
export function PierKeeperMark({ className = "h-7 w-7 shrink-0" }: { className?: string }) {
  return <img src={mark} alt="" aria-hidden="true" className={className} />;
}

/** Keep one accessible name even when compact navigation shows only the mark. */
export function PierKeeperWordmark({ compact = false, className = "h-8" }: {
  compact?: boolean;
  className?: string;
}) {
  return (
    <span className="inline-flex shrink-0">
      <picture>
        {compact && <source media="(max-width: 639px)" srcSet={mark} />}
        <img src={wordmark} alt="" aria-hidden="true" className={className} />
      </picture>
      <span className="sr-only">PierKeeper</span>
    </span>
  );
}

export function TaskBrand({ town }: { town?: string }) {
  if (!town) return <PierKeeperWordmark />;
  return (
    <span className="inline-flex items-center gap-2.5 text-sm font-semibold tracking-tight text-tideline-abyss">
      <PierKeeperMark className="h-8 w-8 shrink-0" />
      {town}
    </span>
  );
}
