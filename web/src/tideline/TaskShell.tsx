import type { ReactNode } from "react";
import { Link } from "react-router";
import { useTenant } from "../tenant/TenantThemeProvider";
import { ChartBackdrop } from "./ChartBackdrop";
import { TaskBrand } from "./PierKeeperMark";

export interface TaskShellProps {
  title: string;
  subtitle?: string;
  step: number;
  totalSteps: number;
  stepLabel: string;
  backTo?: string;
  backLabel?: string;
  children: ReactNode;
}

/**
 * Depth 2 Frosted glass shell for focused single-task flows over a stopped chart.
 */
export function TaskShell({
  title,
  subtitle,
  step,
  totalSteps,
  stepLabel,
  backTo,
  backLabel,
  children,
}: TaskShellProps) {
  const tenant = useTenant();
  const stepText = `Step ${step} of ${totalSteps} · ${stepLabel}`;
  const stepCount = Math.max(0, totalSteps);

  return (
    <main className="tideline-surface tideline-type relative isolate flex min-h-[calc(100vh-var(--env-banner-h,0px)-3.5rem)] flex-col items-center justify-center overflow-hidden px-4 py-8 sm:py-12">
      <ChartBackdrop />
      <div
        aria-hidden="true"
        className="tideline-veil-task pointer-events-none absolute inset-0 -z-10"
      />
      <section
        aria-label={title}
        className="tideline-glass-task relative w-full max-w-2xl rounded-2xl border border-tideline-line p-6 sm:p-8"
      >
        {backTo && (
          <div className="mb-3">
            <Link
              to={backTo}
              className="inline-flex min-h-11 items-center rounded-xs text-sm font-medium text-tideline-slate transition-colors hover:text-tideline-abyss hover:underline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta motion-reduce:transition-none"
            >
              {`← ${backLabel ?? "Back to harbor"}`}
            </Link>
          </div>
        )}

        <header className="mb-6">
          <div className="mb-4 flex flex-wrap items-center justify-between gap-3">
            <TaskBrand town={tenant?.name} />
            <p className="tideline-tabular text-xs font-medium tracking-wide text-tideline-magenta">
              {stepText}
            </p>
          </div>

          <h1 className="text-2xl font-semibold tracking-tight text-tideline-abyss">
            {title}
          </h1>

          {subtitle && (
            <p className="mt-1.5 text-sm leading-relaxed text-tideline-slate">
              {subtitle}
            </p>
          )}

          {stepCount > 0 && (
            <div aria-hidden="true" className="mt-4 flex gap-1.5">
              {Array.from({ length: stepCount }, (_, index) => {
                const done = index + 1 <= step;
                return (
                  <span
                    key={index}
                    className={`h-1 flex-1 rounded-full ${
                      done ? "bg-tideline-magenta" : "bg-tideline-line"
                    }`}
                  />
                );
              })}
            </div>
          )}
        </header>

        {children}
      </section>
    </main>
  );
}
