import { Link, useLocation } from "react-router";
import type { ReactNode } from "react";
import { isSidePosition, useOptionalConsole } from "../nav/consoleState";
import { Breadcrumb, type BreadcrumbData } from "../tideline/Breadcrumb";

export function PageShell({
  title,
  subtitle,
  backLink,
  breadcrumb,
  layoutMode,
  maxWidth = "max-w-2xl",
  actions,
  children,
}: {
  title: string;
  /** A small control at the top right, beside the title, such as a status indicator. */
  actions?: ReactNode;
  subtitle?: string;
  backLink?: { to: string; label: string };
  /** Console V2 top-left breadcrumb (`<Index> › <Record>`). */
  breadcrumb?: BreadcrumbData;
  /** Override Console layout mode ("full" | "visor" | "left"). */
  layoutMode?: "full" | "visor" | "left";
  /** Tailwind max-width for the content column (default max-w-2xl; e.g. max-w-3xl for wide forms). */
  maxWidth?: string;
  children: ReactNode;
}) {
  const consoleCtx = useOptionalConsole();
  const { pathname } = useLocation();
  const isConsoleRoute = pathname === "/console" || pathname.startsWith("/console/");
  const effectiveMode: "full" | "visor" | "left" =
    layoutMode ??
    (consoleCtx?.enabled && isConsoleRoute && consoleCtx.position === "visor"
      ? "visor"
      : consoleCtx?.enabled && isConsoleRoute && isSidePosition(consoleCtx.position)
        ? "left"
        : "full");

  const mainPadding = effectiveMode === "full" ? "p-4 sm:p-6" : "p-3 sm:p-4";
  const resolvedMaxWidth = effectiveMode === "left" ? "max-w-none" : maxWidth;

  return (
    <main data-page-layout={effectiveMode} className={`tideline-type ${mainPadding}`}>
      <div className={`${resolvedMaxWidth} mx-auto`}>
        {breadcrumb ? (
          <Breadcrumb {...breadcrumb} />
        ) : backLink ? (
          <Link to={backLink.to} className="text-sm font-medium text-tideline-slate hover:text-tideline-abyss hover:underline">
            ← {backLink.label}
          </Link>
        ) : null}
        {actions ? (
          <div className="mt-2 mb-1 flex flex-wrap items-start justify-between gap-3">
            <h1 className={effectiveMode === "visor" ? "text-lg font-semibold tracking-tight text-tideline-abyss" : "text-2xl font-semibold tracking-tight text-tideline-abyss"}>{title}</h1>
            <div className="max-w-full shrink-0">{actions}</div>
          </div>
        ) : (
          <h1 className={effectiveMode === "visor" ? "mt-1 mb-1 text-lg font-semibold tracking-tight text-tideline-abyss" : "mt-2 mb-1 text-2xl font-semibold tracking-tight text-tideline-abyss"}>{title}</h1>
        )}
        {subtitle && effectiveMode !== "visor" && <p className="mb-6 text-sm text-tideline-slate">{subtitle}</p>}
        {children}
      </div>
    </main>
  );
}
