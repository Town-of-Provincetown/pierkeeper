import type { ReactNode } from "react";
import { useTenant } from "../tenant/TenantThemeProvider";
import { ChartBackdrop } from "../tideline/ChartBackdrop";
import { TaskBrand } from "../tideline/PierKeeperMark";

/**
 * Primary button classes for Tideline auth actions.
 * The important background override beats Button's inline brand background.
 */
export const AUTH_PRIMARY_BUTTON_CLASS =
  "bg-tideline-magenta! hover:bg-tideline-magenta-hover! text-white border border-transparent focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta disabled:opacity-60";

/**
 * Secondary button classes for Tideline auth actions.
 */
export const AUTH_SECONDARY_BUTTON_CLASS =
  "border-tideline-line bg-tideline-paper/80 text-tideline-abyss! hover:bg-tideline-paper focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta disabled:opacity-50";

/**
 * High-contrast link classes inside Tideline auth cards.
 */
export const AUTH_LINK_CLASS =
  "inline-block py-1 font-medium text-tideline-slate hover:text-tideline-abyss hover:underline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta rounded-xs";

export function useBrand(): string {
  const t = useTenant();
  return t?.theme.primaryColor ?? "#0f172a";
}

export function AuthShell({ title, children }: { title: string; children: ReactNode }) {
  const tenant = useTenant();

  return (
    <main className="tideline-surface tideline-type relative isolate grid min-h-[calc(100vh-var(--env-banner-h,0px)-3.5rem)] place-items-center overflow-hidden px-4 py-8 sm:py-12">
      <ChartBackdrop />
      <div aria-hidden="true" className="tideline-veil-task pointer-events-none absolute inset-0 -z-10" />
      <div className="tideline-glass-task relative w-full max-w-sm rounded-xl border border-tideline-line p-6 sm:p-8">
        <div className="mb-5 flex items-center gap-2.5">
          <TaskBrand town={tenant?.name} />
        </div>
        <h1 className="mb-6 text-2xl font-semibold tracking-tight text-tideline-abyss">
          {title}
        </h1>
        {children}
      </div>
    </main>
  );
}

export function Notice({ kind = "info", children }: { kind?: "info" | "error" | "success"; children: ReactNode }) {
  const cls =
    kind === "error"
      ? "border-tideline-magenta/40 border-l-4 border-l-tideline-magenta text-tideline-magenta"
      : kind === "success"
        ? "border-emerald-700/35 border-l-4 border-l-emerald-700 text-tideline-abyss"
        : "border-tideline-line border-l-4 border-l-tideline-slate text-tideline-slate";
  return <div className={`mb-4 rounded-lg border bg-tideline-paper px-3.5 py-2.5 text-sm leading-relaxed ${cls}`}>{children}</div>;
}
