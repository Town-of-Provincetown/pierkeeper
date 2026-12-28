import { useEffect, useState, type RefObject } from "react";
import { Link, useLocation } from "react-router";
import { useAuth } from "../auth/AuthProvider";
import { can, isTownAdmin, PERMISSION_RECORD_SALES } from "../auth/permissions";
import { authPageHref } from "../auth/safeNext";
import { useBrand } from "../auth/ui";
import { useChartSearch, useFrameTowns, useViewerMemberships } from "../map/MapFrame";
import { balanceButton } from "../payments/balanceText";
import { personPhotoUrl } from "../people/PersonAvatar";
import { ContextLink } from "../tenant/ContextLink";
import { contextHref, currentBasePath } from "../tenant/context";
import { useTenant } from "../tenant/TenantThemeProvider";
import { AuthorityLogo, safeAuthorityLogoUrl } from "../tideline/AuthorityLogo";
import { ChartSearch } from "../tideline/ChartSearch";
import { PierKeeperMark, PierKeeperWordmark } from "../tideline/PierKeeperMark";
import { useConsole } from "./consoleState";
import { ConsolePositionButtons } from "./ConsolePositionButtons";
import { CountBadge } from "./CountBadge";
import { NotificationBell } from "./NotificationBell";
import { AccountMenu, MenuIcon } from "./ResidentBar";
import {
  ACCOUNT_LINKS,
  RESIDENT_LINKS,
  RESIDENT_SIGNED_IN_LINKS,
  isActive,
  type NavArea,
  type NavItem,
} from "./navLinks";
import { useInboxCount } from "./useInboxCount";
import { useMyBalance } from "./useMyBalance";

/**
 * Unified floating Tideline glass top pill shared across floating chart pages and Console V2.
 */
export function ConsoleTopPill({
  area,
  consoleEnabled,
  drawerOpen,
  onToggleDrawer,
  drawerToggleRef,
}: {
  area: NavArea;
  consoleEnabled: boolean;
  drawerOpen: boolean;
  onToggleDrawer: () => void;
  drawerToggleRef: RefObject<HTMLButtonElement | null>;
}) {
  const tenant = useTenant();
  const brand = useBrand();
  const { me, loading, logout } = useAuth();
  const { pathname, search } = useLocation();
  const { position, selectedRecord, requestPosition, retractAndClearSelection } = useConsole();
  const { towns } = useFrameTowns();
  const { selectTown, selectHarbor, selectMooring } = useChartSearch();
  const memberships = useViewerMemberships(area === "resident");
  const here = currentBasePath() + pathname + search;
  const [mobileOpen, setMobileOpen] = useState(false);

  useEffect(() => setMobileOpen(false), [pathname, area, position]);

  const isAdminView = consoleEnabled && area === "admin";
  // The admin menu is in every Console position (#843). In Half and Full it is a column in the panel at
  // 768px and wider, so the toggle shows only below 768px there. In the other positions it is a drawer.
  const menuInPanel = isAdminView && (position === "half" || position === "full");
  const showDrawerToggle = consoleEnabled;
  const showSelectionActions = consoleEnabled && position === "retracted" && selectedRecord !== null;

  const links: NavItem[] =
    tenant && !isAdminView ? [...RESIDENT_LINKS, ...(me ? RESIDENT_SIGNED_IN_LINKS : [])] : [];
  const balance = useMyBalance(!!me && !!tenant && !isAdminView);
  const personalInboxCount = useInboxCount("personal", !!me && !!tenant && !isAdminView);
  const owed = !isAdminView ? balanceButton(balance.dueCents, balance.unbilledCents) : null;

  const brandLabel = tenant?.name ?? "PierKeeper";
  const hasApprovedLogo = Boolean(tenant && safeAuthorityLogoUrl(tenant.theme.logoUrl));

  const linkClass = (item: NavItem) =>
    `rounded-full px-3 py-1.5 text-sm font-medium focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[#C8197C] ${
      isActive(item, pathname)
        ? "bg-[#0D1B1E]/10 text-[#0D1B1E]"
        : "text-[#3F5157] hover:bg-[#0D1B1E]/6 hover:text-[#0D1B1E]"
    }`;

  const brandClass =
    "flex min-w-0 shrink-0 items-center gap-2 rounded-md text-sm font-bold text-[#0D1B1E] hover:text-[#A8146A] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[#C8197C] sm:max-w-56 sm:text-base";

  const signInClass =
    "whitespace-nowrap rounded-full px-3 py-1.5 text-sm font-medium text-[#0D1B1E] hover:bg-[#0D1B1E]/6 hover:text-[#A8146A] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[#C8197C]";

  const createAccountClass =
    "whitespace-nowrap rounded-full bg-tideline-magenta px-3.5 py-1.5 text-sm font-semibold text-white hover:bg-tideline-magenta-hover focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[#C8197C]";

  const brandContent = tenant ? (
    <>
      <AuthorityLogo
        src={tenant.theme.logoUrl}
        alt={`${brandLabel} logo`}
        className="h-7 max-w-10 shrink-0 rounded-md object-contain sm:h-8 sm:max-w-24"
        fallback={<PierKeeperMark className="h-7 w-7 shrink-0" />}
      />
      <span className="sr-only sm:not-sr-only sm:truncate">{brandLabel}</span>
    </>
  ) : (
    <PierKeeperWordmark compact className="h-7" />
  );

  const accountName = me ? me.displayName || me.email || me.impersonation?.targetName || "Account" : "";

  return (
    <header
      data-console-pill={consoleEnabled ? "true" : undefined}
      className="tideline-glass-place tideline-type fixed inset-x-3 top-[calc(var(--env-banner-h,0px)+var(--impersonation-bar-h,0px)+0.75rem)] z-30 rounded-2xl print:hidden"
    >
      <nav
        aria-label={isAdminView ? "Admin" : "Main"}
        data-console-pill-columns={consoleEnabled ? "true" : undefined}
        className={`relative flex h-14 min-w-0 items-center gap-1 px-2 sm:gap-2 sm:px-4 ${
          consoleEnabled ? "lg:grid lg:grid-cols-[minmax(0,1fr)_11rem_minmax(0,1fr)]" : ""
        }`}
      >
        <div className="flex min-w-0 flex-1 items-center gap-1 sm:gap-2">
          {showDrawerToggle && (
            <button
              ref={drawerToggleRef}
              type="button"
              onClick={onToggleDrawer}
              aria-expanded={drawerOpen}
              aria-controls="admin-sidebar"
              aria-label={drawerOpen ? "Close admin menu" : "Open admin menu"}
              data-admin-menu-toggle="true"
              className={`inline-flex min-h-11 min-w-11 shrink-0 items-center justify-center rounded-full text-tideline-abyss hover:bg-tideline-abyss/6 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta${
                menuInPanel ? " md:hidden" : ""
              }`}
            >
              <MenuIcon open={drawerOpen} />
            </button>
          )}

          {isAdminView ? (
            <Link
              to="/"
              aria-label={hasApprovedLogo ? brandLabel : undefined}
              className={brandClass}
            >
              {brandContent}
            </Link>
          ) : tenant ? (
            <ContextLink
              href={contextHref(null, "/")}
              aria-label={hasApprovedLogo ? brandLabel : undefined}
              className={brandClass}
            >
              {brandContent}
            </ContextLink>
          ) : (
            <Link to="/" className={brandClass}>
              {brandContent}
            </Link>
          )}

          {!isAdminView && links.length > 0 && (
            <div className="hidden shrink-0 items-center gap-1 lg:flex">
              {links.map((l) => (
                <Link
                  key={l.to}
                  to={l.to}
                  className={`${linkClass(l)} inline-flex items-center gap-1.5`}
                  aria-current={isActive(l, pathname) ? "page" : undefined}
                >
                  {l.label}
                  {l.badge === "inbox" && (
                    <CountBadge count={personalInboxCount} label="unread conversations" />
                  )}
                </Link>
              ))}
            </div>
          )}

          {/* One search box on the left does all searches: the chart and, when signed in, the records (#843). */}
          <ChartSearch
            towns={towns}
            onSelectTown={selectTown}
            onSelectHarbor={selectHarbor}
            onSelectMooring={selectMooring}
            memberships={me ? memberships?.municipalities : undefined}
            records={!!me}
            className="min-w-0 flex-1 lg:max-w-md"
          />

          {showSelectionActions && selectedRecord && (
            <div
              data-console-selection-actions="true"
              className="flex min-w-0 shrink items-center gap-1 overflow-hidden rounded-full border border-tideline-line bg-tideline-paper px-1.5 py-0.5 text-xs sm:gap-1.5 sm:px-2.5 sm:py-1"
            >
              <span className="tideline-mono min-w-0 max-w-24 truncate font-semibold text-tideline-abyss sm:max-w-44">
                {selectedRecord.label}
              </span>
              <button
                type="button"
                onClick={() => requestPosition("visor")}
                className="shrink-0 rounded-full bg-tideline-magenta px-1.5 py-1 font-semibold text-white transition-colors hover:bg-tideline-magenta-hover focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta sm:px-2.5"
              >
                Open
              </button>
              <button
                type="button"
                onClick={retractAndClearSelection}
                aria-label="Clear selection"
                className="shrink-0 rounded-full px-1 py-1 font-medium text-tideline-slate hover:bg-tideline-fog hover:text-tideline-abyss focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta sm:px-2"
              >
                Clear
              </button>
            </div>
          )}

          {isAdminView && tenant && (
            <Link
              to="/console/issue"
              className="hidden shrink-0 whitespace-nowrap rounded-full bg-tideline-magenta px-3 py-1.5 text-xs font-semibold text-white transition-colors hover:bg-tideline-magenta-hover sm:inline-flex sm:min-h-9 sm:items-center"
            >
              + Issue a permit
            </Link>
          )}
          {isAdminView && tenant && can(me, PERMISSION_RECORD_SALES) && (
            <Link
              to="/console/sell"
              className="hidden shrink-0 whitespace-nowrap rounded-full border border-tideline-line bg-tideline-paper px-3 py-1.5 text-xs font-medium text-tideline-abyss transition-colors hover:bg-tideline-fog sm:inline-flex sm:min-h-9 sm:items-center"
            >
              + Sell a Product
            </Link>
          )}
        </div>

        {/* The middle column stays empty: the Console tab (ConsoleGrip) sits over it. */}
        {consoleEnabled && <div aria-hidden="true" data-console-grip-slot="true" className="hidden lg:block" />}

        <div className="ml-auto flex shrink-0 items-center justify-end gap-1 sm:gap-2 lg:min-w-0">
          {owed && (
            <Link
              to="/account/payments"
              aria-label={owed.label}
              aria-current={pathname === "/account/payments" ? "page" : undefined}
              className={`tideline-tabular inline-flex items-center whitespace-nowrap rounded-full px-3 py-1 text-sm font-semibold ${
                owed.due
                  ? "bg-tideline-magenta text-white hover:bg-tideline-magenta-hover"
                  : "border border-tideline-line bg-tideline-fog text-tideline-slate hover:bg-tideline-deep"
              }`}
            >
              {owed.text}
            </Link>
          )}

          {consoleEnabled && <ConsolePositionButtons className="hidden lg:flex" />}

          <NotificationBell
            area={isAdminView ? "admin" : "personal"}
            enabled={isAdminView ? !!tenant && isTownAdmin(me) : !!me && !!tenant}
            tone={consoleEnabled ? "tideline" : undefined}
            dark={false}
          />

          {isAdminView && !loading && me && (
            <>
              <AccountMenu
                name={accountName}
                email={me.email}
                photoUrl={personPhotoUrl("personal", null, me.photoUpdatedAt)}
                brand={brand}
                links={tenant ? ACCOUNT_LINKS : []}
                inboxCount={personalInboxCount}
                floating
                compactName
                onSignOut={() => void logout()}
              />
            </>
          )}

          {!isAdminView && (
            <>
              <div className="hidden items-center gap-2 lg:flex">
                {!loading &&
                  (me ? (
                    <AccountMenu
                      name={accountName}
                      email={me.email}
                      photoUrl={personPhotoUrl("personal", null, me.photoUpdatedAt)}
                      brand={brand}
                      links={tenant ? ACCOUNT_LINKS : []}
                      inboxCount={personalInboxCount}
                      floating
                      onSignOut={() => void logout()}
                    />
                  ) : (
                    <>
                      <ContextLink href={authPageHref("login", here)} className={signInClass}>
                        Sign in
                      </ContextLink>
                      <ContextLink
                        href={authPageHref("register", here)}
                        className={createAccountClass}
                      >
                        Create account
                      </ContextLink>
                    </>
                  ))}
              </div>
              <button
                type="button"
                onClick={() => setMobileOpen((o) => !o)}
                aria-expanded={mobileOpen}
                aria-controls="resident-menu"
                aria-label={mobileOpen ? "Close menu" : "Open menu"}
                className="rounded-full p-2 text-[#0D1B1E] hover:bg-[#0D1B1E]/6 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[#C8197C] lg:hidden"
              >
                <MenuIcon open={mobileOpen} />
              </button>
            </>
          )}
        </div>
      </nav>

      {!isAdminView && mobileOpen && (
        <nav
          aria-label="Mobile"
          id="resident-menu"
          className="relative rounded-b-2xl border-t border-tideline-line/80 bg-tideline-paper/95 px-4 py-3 lg:hidden"
        >
          <div className="flex flex-col gap-1">
            {me &&
              tenant &&
              RESIDENT_SIGNED_IN_LINKS.filter((l) => l.badge === "inbox").map((l) => (
                <Link
                  key={l.to}
                  to={l.to}
                  className={`${linkClass(l)} inline-flex items-center gap-2`}
                  aria-current={isActive(l, pathname) ? "page" : undefined}
                >
                  {l.label}
                  <CountBadge count={personalInboxCount} label="unread conversations" />
                </Link>
              ))}
            {links
              .filter((l) => l.badge !== "inbox")
              .map((l) => (
                <Link
                  key={l.to}
                  to={l.to}
                  className={linkClass(l)}
                  aria-current={isActive(l, pathname) ? "page" : undefined}
                >
                  {l.label}
                </Link>
              ))}
            {me &&
              tenant &&
              ACCOUNT_LINKS.map((l) => (
                <Link
                  key={l.to}
                  to={l.to}
                  className={linkClass(l)}
                  aria-current={isActive(l, pathname) ? "page" : undefined}
                >
                  {l.label}
                </Link>
              ))}
            {!loading &&
              (me ? (
                <button
                  type="button"
                  onClick={() => void logout()}
                  className="mt-2 rounded-md px-3 py-1.5 text-left text-sm text-[#3F5157] hover:bg-[#0D1B1E]/6 hover:text-[#0D1B1E] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[#C8197C]"
                >
                  Sign out ({me.email})
                </button>
              ) : (
                <>
                  <ContextLink href={authPageHref("login", here)} className={signInClass}>
                    Sign in
                  </ContextLink>
                  <ContextLink href={authPageHref("register", here)} className={createAccountClass}>
                    Create account
                  </ContextLink>
                </>
              ))}
          </div>
        </nav>
      )}
    </header>
  );
}
