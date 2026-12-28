import { useEffect, useState } from "react";
import { Link, useLocation, useNavigate } from "react-router";
import type { InventoryRoot } from "@harbor/core";
import { api } from "../auth/csrf";
import { useAuth } from "../auth/AuthProvider";
import { can, isTownAdmin, PERMISSION_RECORD_SALES } from "../auth/permissions";
import { useTenant } from "../tenant/TenantThemeProvider";
import { AdminMenu } from "./AdminMenu";
import { NotificationBell } from "./NotificationBell";
import { MenuIcon } from "./ResidentBar";
import { UniversalSearch } from "./UniversalSearch";
import { AuthorityLogo } from "../tideline/AuthorityLogo";
import { PierKeeperMark, PierKeeperWordmark } from "../tideline/PierKeeperMark";
import { ADMIN_GROUPS, COMPLIANCE_GROUP, PLATFORM_GROUP, TRACKER_GROUP, inventoryMenuKey, type NavItem } from "./navLinks";
import { useActionItems } from "./useActionItems";
import { useInboxCount } from "./useInboxCount";
import { useOpenCount } from "./useOpenCount";
import "./AdminNav.css";

function CloseIcon() {
  return (
    <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <path d="M6 6l12 12M18 6L6 18" />
    </svg>
  );
}

// Legacy AdminBar for older callers. Use Tideline ConsoleTopPill for Console V2.
// Clicking × returns to the chart ("/" in both a town and the platform console).
export function AdminBar({
  drawerOpen,
  onToggleDrawer,
  onCloseToChart,
}: {
  drawerOpen: boolean;
  onToggleDrawer: () => void;
  onCloseToChart?: () => void;
}) {
  const tenant = useTenant();
  const { me } = useAuth();
  const navigate = useNavigate();
  const handleClose = onCloseToChart ?? (() => navigate("/"));

  return (
    <header className="shrink-0 border-b border-tideline-line bg-tideline-paper/80 print:hidden">
      <nav aria-label="Admin" className="relative flex flex-wrap items-center gap-2 px-4 py-3">
        <button
          type="button"
          onClick={onToggleDrawer}
          aria-expanded={drawerOpen}
          aria-controls="admin-sidebar"
          aria-label={drawerOpen ? "Close admin menu" : "Open admin menu"}
          className="shrink-0 rounded-lg p-1.5 text-tideline-slate hover:bg-tideline-fog hover:text-tideline-abyss md:hidden"
        >
          <MenuIcon open={drawerOpen} />
        </button>

        <div className="flex min-w-0 items-center gap-2">
          {tenant ? (
            <>
              <AuthorityLogo
                src={tenant.theme.logoUrl}
                alt={`${tenant.name} logo`}
                className="h-7 max-w-20 shrink-0 rounded-md object-contain"
                fallback={<PierKeeperMark className="h-6 w-6 shrink-0" />}
              />
              <span className="max-w-full truncate text-sm font-bold text-tideline-abyss sm:text-base">
                {tenant.name}
              </span>
            </>
          ) : (
            <PierKeeperWordmark compact className="h-6" />
          )}
          <span className="shrink-0 rounded-sm bg-tideline-abyss px-2 py-0.5 text-[11px] font-semibold uppercase tracking-wide text-white">
            Console
          </span>
        </div>

        <div className="ml-auto flex shrink-0 flex-wrap items-center gap-2 text-xs sm:text-sm">
          <UniversalSearch compactOnMobile />
          {tenant && (
            <Link
              to="/console/issue"
              className="hidden rounded-lg bg-tideline-magenta px-3 py-1.5 font-semibold text-white transition-colors hover:bg-tideline-magenta-hover sm:inline-block"
            >
              + Issue a permit
            </Link>
          )}
          {tenant && can(me, PERMISSION_RECORD_SALES) && (
            <Link
              to="/console/sell"
              className="hidden rounded-lg border border-tideline-line bg-tideline-paper px-3 py-1.5 font-medium text-tideline-abyss transition-colors hover:bg-tideline-fog sm:inline-block"
            >
              + Sell a Product
            </Link>
          )}
          <NotificationBell area="admin" enabled={!!tenant && isTownAdmin(me)} tone="tideline" />
          {me && <span className="hidden max-w-44 truncate text-xs text-tideline-muted lg:inline">{me.email}</span>}
          <button
            type="button"
            onClick={handleClose}
            aria-label="Return to chart"
            title="Return to chart"
            className="inline-flex min-h-9 min-w-9 items-center justify-center rounded-lg border border-tideline-line bg-tideline-paper p-1.5 text-tideline-slate transition-colors hover:bg-tideline-fog hover:text-tideline-abyss"
          >
            <CloseIcon />
          </button>
        </div>
      </nav>
    </header>
  );
}

// AdminSidebar groups operations, records and configuration inside the Console sheet.
// placement "panel" is the column in Half and Full (a drawer below 768px). placement "left" and "right"
// is the same menu as a drawer that slides out from that edge in the other Console positions (#843).
// Authority groups need a municipality; Platform, Compliance, and Tracker show for Superusers everywhere.
export function AdminSidebar({
  drawerOpen,
  onCloseDrawer,
  placement = "panel",
}: {
  drawerOpen: boolean;
  onCloseDrawer?: () => void;
  placement?: "panel" | "left" | "right";
}) {
  const tenant = useTenant();
  const { me } = useAuth();
  const isTenantAdmin = !!tenant && isTownAdmin(me);
  const openCount = useOpenCount(isTenantAdmin);
  const { count: actionCount } = useActionItems("admin", isTenantAdmin);
  const inboxCount = useInboxCount("admin", isTenantAdmin);

  const { pathname } = useLocation();
  const [roots, setRoots] = useState<InventoryRoot[]>([]);
  const [loaded, setLoaded] = useState(false);
  const [loadError, setLoadError] = useState(false);

  useEffect(() => {
    if (!isTenantAdmin) return;
    let live = true;
    let generation = 0;
    const load = async () => {
      const request = ++generation;
      try {
        const { data, response } = await api.GET("/admin/inventory");
        if (!live || generation !== request) return;
        setLoadError(!response.ok);
        if (response.ok) {
          setRoots(data ?? []);
          setLoaded(true);
        }
      } catch {
        if (live && generation === request) setLoadError(true);
      }
    };
    void load();
    window.addEventListener("inventory-updated", load);
    window.addEventListener("focus", load);
    return () => {
      live = false;
      window.removeEventListener("inventory-updated", load);
      window.removeEventListener("focus", load);
    };
  }, [isTenantAdmin, tenant?.slug, pathname]);

  // Authority groups need a municipality; Platform, Compliance, and Tracker show for Superusers everywhere.
  const groups = [
    ...(tenant
      ? ADMIN_GROUPS.map((group) => ({
          ...group,
          links:
            group.heading === "Manifest"
              ? [
                  ...roots.map((root): NavItem => ({
                    to: `/console/inventory-records/${root.id}`,
                    label: root.name,
                    menuKey: inventoryMenuKey(tenant.slug, root.id),
                  })),
                  ...group.links,
                ]
              : group.links,
        }))
      : []),
    ...(me?.isPlatformAdmin ? [PLATFORM_GROUP, COMPLIANCE_GROUP, TRACKER_GROUP] : []),
  ].map((g) => ({ ...g, links: g.links.filter((l) => !l.permission || can(me, l.permission)) }));

  return (
    <>
      {drawerOpen && onCloseDrawer && (
        <button
          type="button"
          aria-label="Close admin menu"
          onClick={onCloseDrawer}
          className={`absolute inset-0 z-10 bg-tideline-abyss/20 print:hidden ${placement === "panel" ? "md:hidden" : ""}`}
        />
      )}
      <aside
        id="admin-sidebar"
        aria-label="Admin pages"
        data-admin-menu-placement={placement}
        className={
          placement === "panel"
            ? `${
                drawerOpen ? "flex" : "hidden"
              } print:hidden absolute inset-y-0 left-0 z-20 w-60 shrink-0 flex-col overflow-hidden border-r border-tideline-line bg-tideline-paper p-3 shadow-lg md:static md:flex md:bg-tideline-paper/60 md:shadow-none`
            : `${drawerOpen ? "flex" : "hidden"} tideline-admin-menu-drawer print:hidden absolute inset-y-0 ${
                placement === "right" ? "right-0 border-l" : "left-0 border-r"
              } z-20 w-60 max-w-[85vw] shrink-0 flex-col overflow-hidden border-tideline-line bg-tideline-paper p-3 shadow-lg`
        }
      >
        {/* Only once the signed-in person is known: the links depend on their permissions, and
            the key remounts the menu for another person. Rendering it before /auth/me answered
            meant the key changed from empty to the id, and an arrangement in progress was lost. */}
        {loadError && (
          <p role="alert" className="mb-2 rounded-lg border border-tideline-magenta/35 bg-tideline-paper px-2.5 py-2 text-xs text-tideline-magenta">
            Could not refresh the location links. Open Permits or reload to try again.
          </p>
        )}
        {me && (
          <div className="min-h-0 flex-1">
            <AdminMenu
              key={`${me.id}:${tenant?.slug ?? "platform"}`}
              groups={groups}
              openCount={openCount}
              inboxCount={inboxCount}
              actionCount={actionCount}
              municipality={loaded ? tenant?.slug : undefined}
              loading={isTenantAdmin && (!loaded || loadError)}
            />
          </div>
        )}
      </aside>
    </>
  );
}
