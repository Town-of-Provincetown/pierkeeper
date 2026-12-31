import { useId, type ReactNode } from "react";
import { Link, useLocation } from "react-router";
import { isSidePosition, useOptionalConsole } from "../nav/consoleState";
import { Breadcrumb, type BreadcrumbData } from "./Breadcrumb";

export type DetailsLayoutMode = "full" | "visor" | "left";

export interface DetailsLayoutProps {
  /** Optional sticky phone summary header rendered at the top of the main surface. */
  stickyHeader?: ReactNode;
  /** Legacy back link to the record index or account list (used on personal routes). */
  backLink?: { to: string; label: string };
  /** Console V2 top-left breadcrumb (`<Index> › <Record>`). */
  breadcrumb?: BreadcrumbData;
  /** Override Console layout mode ("full" | "visor" | "left"); defaults from Console context on /console/* routes. */
  layoutMode?: DetailsLayoutMode;
  /** Optional page-level actions aligned with the breadcrumb. */
  actions?: ReactNode;
  /** Persistent state banner stack placed above FactsBox. */
  banner?: ReactNode;
  /** Full-width FactsBox header placed above the two-column body. */
  factsBox: ReactNode;
  /** Left column (one-third width at 1440 px, stacked first at 390 px). */
  left?: ReactNode;
  /** Right column (two-thirds width at 1440 px, stacked second at 390 px). */
  right?: ReactNode;
  /** The column that gets two thirds of the width at 1440 px. Use "left" when the main text comes first. */
  wide?: "left" | "right";
  /** Optional extra content below the two-column layout. */
  children?: ReactNode;
  /** Tailwind max-width utility (default max-w-7xl). */
  maxWidth?: string;
  className?: string;
}

/**
 * Shared Tideline layout for record details pages, adapting to Console Visor, Left side, and full modes.
 */
export function DetailsLayout({
  stickyHeader,
  backLink,
  breadcrumb,
  layoutMode,
  actions,
  banner,
  factsBox,
  left,
  right,
  wide = "right",
  children,
  maxWidth = "max-w-7xl",
  className,
}: DetailsLayoutProps) {
  const consoleCtx = useOptionalConsole();
  const { pathname } = useLocation();
  const isConsoleRoute = pathname === "/console" || pathname.startsWith("/console/");
  const effectiveMode: DetailsLayoutMode =
    layoutMode ??
    (consoleCtx?.enabled && isConsoleRoute && consoleCtx.position === "visor"
      ? "visor"
      : consoleCtx?.enabled && isConsoleRoute && isSidePosition(consoleCtx.position)
        ? "left"
        : "full");

  const isVisor = effectiveMode === "visor";
  const isLeft = effectiveMode === "left";

  const mainPadding = isVisor
    ? "p-3 sm:px-4 sm:py-3"
    : isLeft
      ? "p-3 sm:p-4"
      : "p-4 sm:p-6";

  const spaceY = isVisor ? "space-y-3" : isLeft ? "space-y-4" : "space-y-5";

  return (
    <main
      data-details-layout={effectiveMode}
      className={[
        "tideline-surface tideline-type min-h-full",
        mainPadding,
        className,
      ]
        .filter(Boolean)
        .join(" ")}
    >
      {!isVisor && stickyHeader}
      <div className={`${maxWidth} mx-auto ${spaceY}`}>
        {(breadcrumb || backLink || actions) && (
          <div className="flex flex-wrap items-center justify-between gap-2 sm:gap-3">
            {breadcrumb ? (
              <Breadcrumb {...breadcrumb} />
            ) : backLink ? (
              <nav aria-label="Breadcrumb">
                <Link
                  to={backLink.to}
                  className="inline-flex min-h-10 items-center rounded-xs text-sm font-medium text-tideline-slate transition-colors hover:text-tideline-abyss hover:underline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta motion-reduce:transition-none"
                >
                  {`← ${backLink.label}`}
                </Link>
              </nav>
            ) : (
              <span />
            )}
            {actions && (
              <div className="flex flex-wrap items-center gap-2">{actions}</div>
            )}
          </div>
        )}

        {!isVisor && banner}

        <div className="w-full min-w-0" data-details-header="facts">
          {factsBox}
        </div>

        {!isVisor && (left || right) && (
          <div
            data-details-grid={isLeft ? "single-column" : "two-column"}
            className={
              isLeft
                ? "grid min-w-0 grid-cols-1 items-start gap-4"
                : `grid min-w-0 grid-cols-1 items-start gap-6 ${
                    wide === "left"
                      ? "lg:grid-cols-[minmax(0,2fr)_minmax(0,1fr)]"
                      : "lg:grid-cols-[minmax(0,1fr)_minmax(0,2fr)]"
                  }`
            }
          >
            <div data-details-column="left" className={isLeft ? "min-w-0 space-y-4" : "min-w-0 space-y-6"}>
              {left}
            </div>
            <div data-details-column="right" className={isLeft ? "min-w-0 space-y-4" : "min-w-0 space-y-6"}>
              {right}
            </div>
          </div>
        )}

        {!isVisor && children}
      </div>
    </main>
  );
}

export interface DetailsCardProps {
  /** Optional explicit heading id; defaults to a generated id. */
  headingId?: string;
  title: string;
  /** Optional inline action or link on the right of the card heading. */
  action?: ReactNode;
  status?: "ready" | "loading" | "empty" | "error";
  loadingMessage?: string;
  emptyMessage?: string;
  errorMessage?: string;
  retryLabel?: string;
  onRetry?: () => void;
  children?: ReactNode;
  className?: string;
}

/**
 * Shared Tideline section card used inside DetailsLayout columns for Vessel and Mooring records.
 */
export function DetailsCard({
  headingId,
  title,
  action,
  status = "ready",
  loadingMessage = "Loading…",
  emptyMessage = "No records yet.",
  errorMessage = "Could not load details.",
  retryLabel = "Retry",
  onRetry,
  children,
  className,
}: DetailsCardProps) {
  const generatedId = useId();
  const id = headingId ?? generatedId;

  return (
    <section aria-labelledby={id} className="min-w-0 space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h2
          id={id}
          className="text-base font-semibold tracking-tight text-tideline-abyss"
        >
          {title}
        </h2>
        {action}
      </div>

      <div
        className={[
          "rounded-xl border border-tideline-line bg-tideline-paper p-4",
          className,
        ]
          .filter(Boolean)
          .join(" ")}
      >
        {status === "loading" ? (
          <p role="status" className="text-sm text-tideline-slate">
            {loadingMessage}
          </p>
        ) : status === "error" ? (
          <div role="alert" className="space-y-2.5">
            <p className="text-sm text-tideline-abyss">{errorMessage}</p>
            {onRetry && (
              <button
                type="button"
                onClick={onRetry}
                className="inline-flex min-h-10 items-center justify-center rounded-lg border border-tideline-line bg-tideline-paper px-3 py-1.5 text-xs font-medium text-tideline-abyss transition-colors hover:bg-tideline-fog focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta motion-reduce:transition-none"
              >
                {retryLabel}
              </button>
            )}
          </div>
        ) : status === "empty" ? (
          <p className="text-sm text-tideline-slate">{emptyMessage}</p>
        ) : (
          children
        )}
      </div>
    </section>
  );
}
