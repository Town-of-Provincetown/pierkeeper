import { createContext, useContext, useEffect, useState } from "react";
import { Outlet, useLocation } from "react-router";
import { navAreaForPath, type NavArea } from "./navLinks";
import { ResidentBar } from "./ResidentBar";
import { AdminBar, AdminSidebar } from "./AdminNav";
import { FeedbackButton } from "../feedback/FeedbackButton";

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
// stays at ONE position in the tree whatever the area is, so a page that hides the bar
// is never unmounted and mounted again by the switch.
export function AppLayout() {
  const { pathname } = useLocation();
  const [override, setOverride] = useState<NavArea | null>(null);
  const area = override ?? navAreaForPath(pathname);
  const cleanPath = pathname.length > 1 ? pathname.replace(/\/+$/, "") : pathname;
  const floatingBar = area === "resident" && (cleanPath === "/" || cleanPath === "/explore");
  const [drawerOpen, setDrawerOpen] = useState(false);

  // Close the phone drawer on every navigation.
  useEffect(() => setDrawerOpen(false), [pathname]);

  return (
    <AreaOverride value={setOverride}>
      {/* The screen height less the environment banner, which the server puts above the
          app on non-production deployments (it sets --env-banner-h; 0 in production). */}
      <div
        className="min-h-[calc(100dvh-var(--env-banner-h,0px))] flex flex-col bg-slate-50"
        data-floating-bar={floatingBar ? "true" : undefined}
      >
        {area === "resident" && <ResidentBar floating={floatingBar} />}
        {area === "admin" && <AdminBar drawerOpen={drawerOpen} onToggleDrawer={() => setDrawerOpen((o) => !o)} />}
        <div className="relative flex flex-1">
          {area === "admin" && <AdminSidebar drawerOpen={drawerOpen} />}
          <div className="relative flex-1 min-w-0">
            <Outlet />
          </div>
        </div>
        {/* The feedback button (#25): in the corner of every page, for a signed-in person. */}
        <FeedbackButton />
      </div>
    </AreaOverride>
  );
}
