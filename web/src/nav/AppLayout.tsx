import { createContext, useCallback, useContext, useEffect, useLayoutEffect, useRef, useState, type CSSProperties } from "react";
import { Outlet, useLocation, useNavigate } from "react-router";
import { useAuth } from "../auth/AuthProvider";
import { TwoFactorGate } from "../auth/TwoFactorGate";
import { FeedbackButton } from "../feedback/FeedbackButton";
import { useTenant } from "../tenant/TenantThemeProvider";
import { ChartBackdrop } from "../tideline/ChartBackdrop";
import { AdminBar, AdminSidebar } from "./AdminNav";
import { ImpersonationBar } from "./ImpersonationBar";
import { ResidentBar } from "./ResidentBar";
import { navAreaForPath, type NavArea } from "./navLinks";

// Customer routes that open as a Depth 2 Glass Task sheet over the live/frosted chart (#347).
export function isCustomerSheetPath(pathname: string): boolean {
  const clean = pathname.length > 1 ? pathname.replace(/\/+$/, "") : pathname;
  return (
    clean === "/account" ||
    clean.startsWith("/account/") ||
    clean === "/applications" ||
    clean.startsWith("/applications/") ||
    clean === "/permits" ||
    clean.startsWith("/permits/") ||
    clean === "/invoices" ||
    clean.startsWith("/invoices/")
  );
}

// The path decides the area (navAreaForPath). The one override is "none": a page with
// its own header (the marketing page) hides the bar. The layout owns the value.
const AreaOverride = createContext<(area: NavArea | null) => void>(() => {});

// useNavArea("none") hides the navigation for the current page; null keeps the default.
// It never moves a page into the other area: the URL alone decides that, so a click never
// changes a person's context by surprise. The override ends when the page unmounts.
export function useNavArea(area: "none" | null) {
  const set = useContext(AreaOverride);
  useEffect(() => {
    set(area);
    return () => set(null);
  }, [area, set]);
}

// AppLayout frames every page with the navigation of its area. The page (the Outlet)
// stays at ONE position in the tree across resident/none switches, so a page that hides
// the bar is never unmounted and mounted again by the switch. Console routes render inside
// the Tideline Depth 3 hovering Console sheet over the frosted chart.
export function AppLayout() {
  const { pathname, state } = useLocation();
  const navigate = useNavigate();
  const tenant = useTenant();
  const { me } = useAuth();
  const [override, setOverride] = useState<NavArea | null>(null);
  const denied = pathname === "/console/moorings/log-inspections" && state?.inspectionDenied;
  const area = denied ? "none" : override ?? navAreaForPath(pathname);
  const cleanPath = pathname.length > 1 ? pathname.replace(/\/+$/, "") : pathname;
  const floatingBar = area === "resident" && (cleanPath === "/" || cleanPath === "/explore");
  const customerSheet = area === "resident" && isCustomerSheetPath(cleanPath);
  const [drawerOpen, setDrawerOpen] = useState(false);
  const barRef = useRef<HTMLDivElement>(null);
  const [barHeightPx, setBarHeightPx] = useState<number | null>(null);
  const touchStart = useRef<{ x: number; y: number } | null>(null);

  // Close the phone drawer on every navigation.
  useEffect(() => setDrawerOpen(false), [pathname]);

  const impersonating = !!me?.impersonation;
  useLayoutEffect(() => {
    const el = barRef.current;
    if (!impersonating || !el) {
      setBarHeightPx(null);
      return;
    }
    const measure = () => {
      const h = Math.round(el.getBoundingClientRect().height);
      if (h > 0) setBarHeightPx(h);
    };
    measure();
    if (typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver(measure);
    ro.observe(el);
    return () => ro.disconnect();
  }, [impersonating]);

  const layoutStyle = impersonating
    ? ({ "--impersonation-bar-h": barHeightPx ? `${barHeightPx}px` : "2.75rem" } as CSSProperties)
    : undefined;

  const closeToChart = useCallback(() => navigate("/"), [navigate]);

  useEffect(() => {
    if (area !== "admin" && !customerSheet) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== "Escape" || e.defaultPrevented) return;
      if (document.querySelector('[role="dialog"][aria-modal="true"]')) return;
      if (drawerOpen) {
        setDrawerOpen(false);
        return;
      }
      closeToChart();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [area, customerSheet, drawerOpen, closeToChart]);

  return (
    <AreaOverride value={setOverride}>
      {/* The screen height less the environment banner, which the server puts above the
          app on non-production deployments (it sets --env-banner-h; 0 in production). */}
      {area === "admin" ? (
        <div
          className="tideline-surface tideline-type relative min-h-[calc(100vh-var(--env-banner-h,0px))] overflow-hidden"
          style={layoutStyle}
        >
          <ImpersonationBar barRef={barRef} />

          <div
            aria-hidden="true"
            data-chart-backdrop-wrapper="1"
            className="pointer-events-none fixed inset-x-0 bottom-0 top-[calc(var(--env-banner-h,0px)+var(--impersonation-bar-h,0px))] z-0 overflow-hidden print:hidden"
          >
            <ChartBackdrop />
          </div>

          <div
            data-veil-backdrop="1"
            onClick={(e) => {
              if (e.target === e.currentTarget) closeToChart();
            }}
            className="tideline-veil-desk relative z-20 flex min-h-[calc(100vh-var(--env-banner-h,0px)-var(--impersonation-bar-h,0px))] cursor-pointer flex-col justify-center p-4 pb-20 sm:p-8 lg:px-12 lg:py-8 print:min-h-0 print:cursor-default print:bg-transparent print:p-0"
            title="Click frosted chart margin to return to chart"
          >
            <div className="pointer-events-none mb-2 flex justify-center print:hidden">
              <span className="max-w-full rounded-full border border-tideline-line bg-tideline-paper/90 px-3 py-1 text-center text-xs font-medium text-tideline-slate shadow-xs">
                Click frosted chart margin or press <code>Esc</code> to return to {tenant?.name ?? "Region chart"}
              </span>
            </div>

            <div
              data-sheet-card="1"
              className="tideline-glass-desk tideline-console-sheet relative mx-auto flex h-[calc(100dvh-var(--env-banner-h,0px)-var(--impersonation-bar-h,0px)-8.5rem)] min-h-[420px] w-full cursor-default flex-col overflow-hidden rounded-2xl border-t-[3px] border-t-tideline-abyss sm:h-[calc(100dvh-var(--env-banner-h,0px)-var(--impersonation-bar-h,0px)-6.5rem)] sm:min-h-[540px] print:h-auto print:min-h-0 print:rounded-none print:border-0 print:bg-transparent print:shadow-none"
            >
              <AdminBar
                drawerOpen={drawerOpen}
                onToggleDrawer={() => setDrawerOpen((o) => !o)}
                onCloseToChart={closeToChart}
              />
              <div className="relative flex min-h-0 flex-1">
                <AdminSidebar drawerOpen={drawerOpen} onCloseDrawer={() => setDrawerOpen(false)} />
                <div className="relative min-w-0 flex-1 overflow-y-auto bg-tideline-fog/60 print:overflow-visible print:bg-transparent">
                  <TwoFactorGate>
                    <Outlet />
                  </TwoFactorGate>
                </div>
              </div>
            </div>
          </div>
          {/* The feedback button (#25): in the corner of every page, for a signed-in person. */}
          <FeedbackButton />
        </div>
      ) : customerSheet ? (
        <div
          className="tideline-surface tideline-type relative min-h-[calc(100vh-var(--env-banner-h,0px))] overflow-hidden"
          style={layoutStyle}
        >
          <ImpersonationBar barRef={barRef} />
          <div
            aria-hidden="true"
            data-chart-backdrop-wrapper="1"
            className="pointer-events-none fixed inset-x-0 bottom-0 top-[calc(var(--env-banner-h,0px)+var(--impersonation-bar-h,0px))] z-0 overflow-hidden print:hidden"
          >
            <ChartBackdrop />
          </div>
          <div
            data-resident-veil="1"
            onClick={(e) => {
              if (e.target === e.currentTarget) closeToChart();
            }}
            className="tideline-veil-task relative z-20 flex min-h-[calc(100vh-var(--env-banner-h,0px)-var(--impersonation-bar-h,0px))] cursor-pointer flex-col p-0 sm:p-3 lg:p-4 print:min-h-0 print:cursor-default print:bg-transparent print:p-0"
            title="Click frosted chart margin to return to chart"
          >
            <div
              data-resident-sheet="1"
              className="tideline-glass-task relative mx-auto flex h-[calc(100dvh-var(--env-banner-h,0px)-var(--impersonation-bar-h,0px))] w-full max-w-6xl cursor-default flex-col overflow-hidden rounded-none border-0 sm:h-[calc(100dvh-var(--env-banner-h,0px)-var(--impersonation-bar-h,0px)-1.5rem)] sm:rounded-2xl sm:border sm:border-tideline-line lg:h-[calc(100dvh-var(--env-banner-h,0px)-var(--impersonation-bar-h,0px)-2rem)] print:h-auto print:rounded-none print:border-0 print:bg-transparent print:shadow-none"
            >
              <div
                onTouchStart={(e) => {
                  const t = e.touches[0];
                  if (t) touchStart.current = { x: t.clientX, y: t.clientY };
                }}
                onTouchEnd={(e) => {
                  const s = touchStart.current;
                  touchStart.current = null;
                  const t = e.changedTouches[0];
                  if (!s || !t) return;
                  if (t.clientY - s.y >= 72 || t.clientX - s.x >= 84) closeToChart();
                }}
                className="flex items-center justify-between border-b border-tideline-line/70 bg-tideline-paper/80 px-3 py-1.5 sm:hidden print:hidden"
              >
                <span aria-hidden="true" className="mx-auto h-1 w-10 rounded-full bg-tideline-line" />
                <button
                  type="button"
                  onClick={closeToChart}
                  className="text-xs font-medium text-tideline-slate hover:text-tideline-abyss"
                >
                  Back to chart
                </button>
              </div>
              <ResidentBar onCloseToChart={closeToChart} />
              <div className="relative min-w-0 flex-1 overflow-y-auto bg-tideline-fog/60 print:overflow-visible print:bg-transparent">
                <TwoFactorGate>
                    <Outlet />
                  </TwoFactorGate>
              </div>
            </div>
          </div>
          <FeedbackButton />
        </div>
      ) : (
        <div
          className="min-h-[calc(100dvh-var(--env-banner-h,0px))] flex flex-col bg-slate-50"
          style={layoutStyle}
          data-floating-bar={floatingBar ? "true" : undefined}
        >
          <ImpersonationBar barRef={barRef} />
          {area === "resident" && <ResidentBar floating={floatingBar} />}
          <div className="relative flex flex-1">
            <div className="relative flex-1 min-w-0">
              <TwoFactorGate>
                    <Outlet />
                  </TwoFactorGate>
            </div>
          </div>
          {/* The feedback button (#25): in the corner of every page, for a signed-in person. */}
          <FeedbackButton />
        </div>
      )}
    </AreaOverride>
  );
}
