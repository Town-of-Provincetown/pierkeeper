import { useEffect, useRef, useState } from "react";
import { Link, useLocation } from "react-router";
import { useAuth } from "../auth/AuthProvider";
import { useTenant } from "../tenant/TenantThemeProvider";
import { useBrand } from "../auth/ui";
import { ACCOUNT_LINKS, RESIDENT_LINKS, RESIDENT_SIGNED_IN_LINKS, isActive, type NavItem } from "./navLinks";
import { CountBadge } from "./CountBadge";
import { PersonAvatar, personPhotoUrl } from "../people/PersonAvatar";
import { NotificationBell } from "./NotificationBell";
import { UniversalSearch } from "./UniversalSearch";
import { useMyBalance } from "./useMyBalance";
import { useInboxCount } from "./useInboxCount";
import { balanceButton } from "../payments/balanceText";
import { authPageHref } from "../auth/safeNext";
import { ContextLink } from "../tenant/ContextLink";
import { contextHref, currentBasePath } from "../tenant/context";
import { useChartSearch, useFrameTowns, useViewerMemberships } from "../map/MapFrame";
import { ChartSearch } from "../tideline/ChartSearch";
import { AuthorityLogo, safeAuthorityLogoUrl } from "../tideline/AuthorityLogo";
import { PierKeeperMark, PierKeeperWordmark } from "../tideline/PierKeeperMark";

/**
 * ResidentBar renders the top bar for Customers and Visitors in floating or Paper Tideline glass mode.
 */
export function ResidentBar({ floating = false, onCloseToChart }: { floating?: boolean; onCloseToChart?: () => void }) {
  const tenant = useTenant();
  const brand = useBrand();
  const { me, loading, logout } = useAuth();
  const { pathname, search } = useLocation();
  const { towns } = useFrameTowns();
  const { selectTown, selectHarbor, selectMooring } = useChartSearch();
  const memberships = useViewerMemberships(floating);
  // The sign-in pages stay at the root. The links keep ?next= set to this page without a page load.
  const here = currentBasePath() + pathname + search;
  const [mobileOpen, setMobileOpen] = useState(false);
  useEffect(() => setMobileOpen(false), [pathname]);

  const links: NavItem[] = tenant ? [...RESIDENT_LINKS, ...(me ? RESIDENT_SIGNED_IN_LINKS : [])] : [];
  // A signed-in person with no record in this town receives empty balance and inbox counts.
  const balance = useMyBalance(!!me && !!tenant);
  const inboxCount = useInboxCount("personal", !!me && !!tenant);
  const owed = balanceButton(balance.dueCents, balance.unbilledCents);

  const linkClass = (item: NavItem) =>
    `rounded-full px-3 py-1.5 text-sm font-medium focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[#C8197C] ${
      isActive(item, pathname)
        ? "bg-[#0D1B1E]/10 text-[#0D1B1E]"
        : "text-[#3F5157] hover:bg-[#0D1B1E]/6 hover:text-[#0D1B1E]"
    }`;

  const brandClass =
    "flex min-w-0 shrink-0 items-center gap-2 rounded-md text-sm font-bold text-[#0D1B1E] hover:text-[#A8146A] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[#C8197C] sm:max-w-56 sm:text-base";

  const brandLabel = tenant?.name ?? "PierKeeper";
  const hasApprovedLogo = Boolean(tenant && safeAuthorityLogoUrl(tenant.theme.logoUrl));
  const brandContent = tenant ? (
    <>
      <AuthorityLogo
        src={tenant.theme.logoUrl}
        alt={`${brandLabel} logo`}
        className="h-8 max-w-24 shrink-0 rounded-md object-contain"
        fallback={<PierKeeperMark className="h-7 w-7 shrink-0" />}
      />
      <span className={floating ? "sr-only sm:not-sr-only sm:truncate" : "truncate"}>{brandLabel}</span>
    </>
  ) : (
    <PierKeeperWordmark compact className="h-7" />
  );

  const signInClass =
    "whitespace-nowrap rounded-full px-3 py-1.5 text-sm font-medium text-[#0D1B1E] hover:bg-[#0D1B1E]/6 hover:text-[#A8146A] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[#C8197C]";

  const createAccountClass =
    "whitespace-nowrap rounded-full bg-tideline-magenta px-3.5 py-1.5 text-sm font-semibold text-white hover:bg-tideline-magenta-hover focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[#C8197C]";

  const navContent = (
    <>
      <nav aria-label="Main" className={`relative flex h-14 items-center gap-2 ${floating ? "px-3 sm:px-4" : "px-4"}`}>
        {tenant ? (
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

        <div className="hidden lg:flex shrink-0 items-center gap-1">
          {links.map((l) => (
            <Link key={l.to} to={l.to} className={`${linkClass(l)} inline-flex items-center gap-1.5`} aria-current={isActive(l, pathname) ? "page" : undefined}>
              {l.label}
              {l.badge === "inbox" && <CountBadge count={inboxCount} label="unread conversations" />}
            </Link>
          ))}
        </div>

        {floating && (
          <ChartSearch
            towns={towns}
            onSelectTown={selectTown}
            onSelectHarbor={selectHarbor}
            onSelectMooring={selectMooring}
            memberships={me ? memberships?.municipalities : undefined}
            records={!!me}
            className="min-w-0 flex-1 lg:max-w-md"
          />
        )}

        <div className="ml-auto flex shrink-0 items-center gap-2">
          {/* Over the chart, the one ChartSearch box also finds records (#843). */}
          {!floating && <UniversalSearch />}
          {/* Show unpaid balance across all viewport widths with a direct link to Payments. */}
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
          <NotificationBell area="personal" enabled={!!me && !!tenant} dark={false} />
          <div className="hidden lg:flex items-center gap-2">
            {onCloseToChart && (
              <button
                type="button"
                onClick={onCloseToChart}
                className="rounded-full border border-tideline-line bg-tideline-paper px-3 py-1 text-xs font-medium text-tideline-slate hover:bg-tideline-fog hover:text-tideline-abyss"
              >
                ← Chart
              </button>
            )}
            {!loading && (me ? (
              <AccountMenu
                name={me.displayName || me.email || me.impersonation?.targetName || "Account"}
                email={me.email}
                photoUrl={personPhotoUrl("personal", null, me.photoUpdatedAt)}
                brand={brand}
                links={tenant ? ACCOUNT_LINKS : []}
                inboxCount={inboxCount}
                floating={floating}
                onSignOut={() => void logout()}
              />
            ) : (
              <>
                <ContextLink href={authPageHref("login", here)} className={signInClass}>Sign in</ContextLink>
                <ContextLink href={authPageHref("register", here)} className={createAccountClass}>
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
        </div>
      </nav>

      {mobileOpen && (
        <nav
          aria-label="Mobile"
          id="resident-menu"
          className="relative rounded-b-2xl border-t border-tideline-line/80 bg-tideline-paper/95 px-4 py-3 lg:hidden"
        >
          <div className="flex flex-col gap-1">
            {me && tenant && RESIDENT_SIGNED_IN_LINKS.filter((l) => l.badge === "inbox").map((l) => (
              <Link key={l.to} to={l.to} className={`${linkClass(l)} inline-flex items-center gap-2`} aria-current={isActive(l, pathname) ? "page" : undefined}>
                {l.label}
                <CountBadge count={inboxCount} label="unread conversations" />
              </Link>
            ))}
            {links.filter((l) => l.badge !== "inbox").map((l) => (
              <Link key={l.to} to={l.to} className={linkClass(l)} aria-current={isActive(l, pathname) ? "page" : undefined}>{l.label}</Link>
            ))}
            {me && tenant && ACCOUNT_LINKS.map((l) => (
              <Link key={l.to} to={l.to} className={linkClass(l)} aria-current={isActive(l, pathname) ? "page" : undefined}>
                {l.label}
              </Link>
            ))}
            {!loading && (me ? (
              <button
                type="button"
                onClick={() => void logout()}
                className="mt-2 rounded-md px-3 py-1.5 text-left text-sm text-[#3F5157] hover:bg-[#0D1B1E]/6 hover:text-[#0D1B1E] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[#C8197C]"
              >
                Sign out ({me.email})
              </button>
            ) : (
              <>
                <ContextLink href={authPageHref("login", here)} className={signInClass}>Sign in</ContextLink>
                <ContextLink href={authPageHref("register", here)} className={createAccountClass}>Create account</ContextLink>
              </>
            ))}
          </div>
        </nav>
      )}
    </>
  );

  if (floating) {
    return (
      <header className="tideline-glass-place tideline-type fixed inset-x-3 top-[calc(var(--env-banner-h,0px)+var(--impersonation-bar-h,0px)+0.75rem)] z-30 rounded-2xl">
        {navContent}
      </header>
    );
  }

  return (
    <header className="tideline-type relative z-30 border-b border-tideline-line bg-tideline-paper/92 text-tideline-abyss print:hidden">
      {navContent}
    </header>
  );
}

// AccountMenu shows the signed-in person's account pages and Sign out action.
export function AccountMenu({ name, email, photoUrl, brand, links, inboxCount, floating = false, compactName = false, onSignOut }: {
  name: string;
  email: string;
  photoUrl: string | null;
  brand: string;
  links: NavItem[];
  inboxCount: number;
  floating?: boolean;
  compactName?: boolean;
  onSignOut: () => void;
}) {
  const [open, setOpen] = useState(false);
  const ref = useRef<HTMLDivElement>(null);
  const toggleRef = useRef<HTMLButtonElement>(null);
  const { pathname } = useLocation();
  useEffect(() => setOpen(false), [pathname]);
  useEffect(() => {
    if (!open) return;
    const onDown = (e: MouseEvent) => {
      if (ref.current && !ref.current.contains(e.target as Node)) setOpen(false);
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.defaultPrevented) return;
      if (e.key === "Escape") {
        e.preventDefault();
        e.stopPropagation();
        setOpen(false);
        toggleRef.current?.focus({ preventScroll: true });
      }
    };
    document.addEventListener("mousedown", onDown);
    document.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("mousedown", onDown);
      document.removeEventListener("keydown", onKey);
    };
  }, [open]);

  return (
    <div ref={ref} className="relative">
      <button
        ref={toggleRef}
        type="button"
        onClick={() => setOpen((o) => !o)}
        aria-expanded={open}
        aria-haspopup="true"
        data-floating={floating ? "true" : undefined}
        className={`flex max-w-48 items-center ${
          compactName ? "gap-1 px-1 sm:gap-2 sm:px-2" : "gap-2 px-2"
        } rounded-full py-1 text-sm font-medium text-[#0D1B1E] hover:bg-[#0D1B1E]/6 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[#C8197C] xl:max-w-[16rem]`}
      >
        <PersonAvatar name={name} photoUrl={photoUrl} brand={brand} size="sm" />
        <span className={compactName ? "sr-only sm:not-sr-only sm:truncate" : "truncate"}>{name}</span>
        <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" aria-hidden="true">
          <path d="M6 9l6 6 6-6" />
        </svg>
      </button>
      {open && (
        <div className="absolute right-0 z-40 mt-1 w-56 rounded-xl border border-tideline-line bg-tideline-paper py-1 text-tideline-abyss shadow-lg">
          <div className="truncate px-3 py-2 text-xs text-tideline-muted">{email}</div>
          {links.map((l) => (
            <Link key={l.to} to={l.to} className="flex items-center justify-between gap-2 px-3 py-1.5 text-sm text-tideline-abyss hover:bg-tideline-fog">
              {l.label}
              {l.badge === "inbox" && <CountBadge count={inboxCount} label="unread conversations" />}
            </Link>
          ))}
          <button type="button" onClick={onSignOut} className="block w-full border-t border-tideline-line px-3 py-1.5 text-left text-sm text-tideline-slate hover:bg-tideline-fog hover:text-tideline-abyss">
            Sign out
          </button>
        </div>
      )}
    </div>
  );
}

export function MenuIcon({ open }: { open: boolean }) {
  return (
    <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" aria-hidden="true">
      {open ? <path d="M6 6l12 12M18 6L6 18" /> : <path d="M4 7h16M4 12h16M4 17h16" />}
    </svg>
  );
}
