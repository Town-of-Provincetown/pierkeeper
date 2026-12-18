import { useCallback, useEffect, useId, useMemo, useRef, useState, type KeyboardEvent } from "react";
import { createPortal } from "react-dom";
import { useLocation, useNavigate } from "react-router";
import type { components } from "@harbor/core";
import { useAuth } from "../auth/AuthProvider";
import { clientFor } from "../auth/csrf";
import { formatPhone } from "../lib/phone";
import { useTenant } from "../tenant/TenantThemeProvider";
import { contextHref, switchContext } from "../tenant/context";
import { StateGlyph, stateForDomainStatus } from "../tideline/StateGlyph";

type SearchResult = components["schemas"]["SearchResult"];
type SearchPersonItem = components["schemas"]["SearchPersonItem"];
type SearchVesselItem = components["schemas"]["SearchVesselItem"];
type SearchMooringItem = components["schemas"]["SearchMooringItem"];
type SearchSlipItem = components["schemas"]["SearchSlipItem"];
type SearchPermitItem = components["schemas"]["SearchPermitItem"];

type FlatOption =
  | { kind: "person"; item: SearchPersonItem }
  | { kind: "vessel"; item: SearchVesselItem }
  | { kind: "mooring"; item: SearchMooringItem }
  | { kind: "slip"; item: SearchSlipItem }
  | { kind: "permit"; item: SearchPermitItem };

const SEARCH_DEBOUNCE_MS = 150;

const EMPTY_RESULT: SearchResult = {
  people: [],
  vessels: [],
  moorings: [],
  slips: [],
  permits: [],
};

function displayPhone(raw?: string | null): string {
  if (!raw) return "";
  return formatPhone(raw) || raw;
}

function statusPill(status: string, fallbackLabel?: string) {
  const glyph = stateForDomainStatus(status);
  const label = fallbackLabel ?? status.replace(/_/g, " ");
  if (glyph) {
    return (
      <span className="inline-flex shrink-0 items-center rounded-full border border-tideline-line bg-tideline-fog px-2 py-0.5 text-xs font-medium text-tideline-abyss">
        <StateGlyph state={glyph} label={label} size="sm" />
      </span>
    );
  }
  return (
    <span className="inline-flex shrink-0 items-center rounded-full border border-tideline-line bg-tideline-fog px-2 py-0.5 text-xs font-medium capitalize text-tideline-slate">
      {label}
    </span>
  );
}

/**
 * UniversalSearch renders the top search trigger pill and Cmd/Ctrl+K command bar
 * for signed-in Customers, Admins, and Superusers.
 */
export function UniversalSearch({
  compactOnMobile = false,
  className,
}: {
  compactOnMobile?: boolean;
  className?: string;
}) {
  const { me } = useAuth();
  const tenant = useTenant();
  const navigate = useNavigate();
  const { pathname, search } = useLocation();

  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState("");
  const [results, setResults] = useState<SearchResult>(EMPTY_RESULT);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState(false);
  const [activeIndex, setActiveIndex] = useState(-1);

  const triggerRef = useRef<HTMLButtonElement | null>(null);
  const inputRef = useRef<HTMLInputElement | null>(null);
  const requestSeqRef = useRef(0);
  const wasOpenRef = useRef(false);

  const listboxId = useId();
  const peopleHeadingId = `${listboxId}-people`;
  const vesselsHeadingId = `${listboxId}-vessels`;
  const mooringsHeadingId = `${listboxId}-moorings`;
  const slipsHeadingId = `${listboxId}-slips`;
  const permitsHeadingId = `${listboxId}-permits`;

  const close = useCallback(() => {
    setOpen(false);
    setActiveIndex(-1);
  }, []);

  // Close when navigating to another page.
  useEffect(() => {
    setOpen(false);
    setActiveIndex(-1);
  }, [pathname, search]);

  // Global Cmd/Ctrl+K shortcut and Escape handler for signed-in users.
  useEffect(() => {
    if (!me) return;
    const onKeyDown = (ev: globalThis.KeyboardEvent) => {
      if ((ev.metaKey || ev.ctrlKey) && !ev.altKey && ev.key.toLowerCase() === "k") {
        ev.preventDefault();
        setOpen((prev) => !prev);
        return;
      }
      if (open && ev.key === "Escape") {
        ev.preventDefault();
        ev.stopPropagation();
        close();
      }
    };
    window.addEventListener("keydown", onKeyDown, true);
    return () => window.removeEventListener("keydown", onKeyDown, true);
  }, [me, open, close]);

  // Focus input on open and restore focus to trigger on close.
  useEffect(() => {
    if (open) {
      wasOpenRef.current = true;
      inputRef.current?.focus();
      const raf = window.requestAnimationFrame(() => inputRef.current?.focus());
      return () => window.cancelAnimationFrame(raf);
    }
    if (wasOpenRef.current) {
      wasOpenRef.current = false;
      triggerRef.current?.focus();
    }
  }, [open]);

  const trimmedQuery = query.trim();

  useEffect(() => {
    if (!open || !me) return;
    const seq = ++requestSeqRef.current;
    if (!trimmedQuery) {
      setResults(EMPTY_RESULT);
      setLoading(false);
      setError(false);
      setActiveIndex(-1);
      return;
    }

    setLoading(true);
    setError(false);

    const controller = new AbortController();
    const timer = window.setTimeout(() => {
      void clientFor(tenant?.slug ?? null)
        .GET("/search", {
          params: { query: { q: trimmedQuery } },
          signal: controller.signal,
        })
        .then(({ data, response }) => {
          if (controller.signal.aborted || seq !== requestSeqRef.current) return;
          if (!response.ok || !data) {
            throw new Error(`Universal search failed (${response.status})`);
          }
          setResults(data);
          setLoading(false);
          setActiveIndex(0);
        })
        .catch(() => {
          if (controller.signal.aborted || seq !== requestSeqRef.current) return;
          setResults(EMPTY_RESULT);
          setLoading(false);
          setError(true);
          setActiveIndex(-1);
        });
    }, SEARCH_DEBOUNCE_MS);

    return () => {
      window.clearTimeout(timer);
      controller.abort();
    };
  }, [open, me, tenant?.slug, trimmedQuery]);

  const flatOptions = useMemo<FlatOption[]>(() => {
    const out: FlatOption[] = [];
    for (const item of results.people) out.push({ kind: "person", item });
    for (const item of results.vessels) out.push({ kind: "vessel", item });
    for (const item of results.moorings) out.push({ kind: "mooring", item });
    for (const item of results.slips) out.push({ kind: "slip", item });
    for (const item of results.permits) out.push({ kind: "permit", item });
    return out;
  }, [results]);

  const openDestination = useCallback(
    (to: string, tenantSlug?: string | null) => {
      close();
      setQuery("");
      if (tenantSlug && tenantSlug !== tenant?.slug) {
        switchContext(contextHref(tenantSlug, to));
        return;
      }
      navigate(to);
    },
    [close, navigate, tenant?.slug],
  );

  const handleInputKeyDown = (ev: KeyboardEvent<HTMLInputElement>) => {
    if (ev.key === "ArrowDown") {
      ev.preventDefault();
      if (flatOptions.length === 0) return;
      setActiveIndex((prev) => (prev + 1) % flatOptions.length);
      return;
    }
    if (ev.key === "ArrowUp") {
      ev.preventDefault();
      if (flatOptions.length === 0) return;
      setActiveIndex((prev) => (prev <= 0 ? flatOptions.length - 1 : prev - 1));
      return;
    }
    if (ev.key === "Home" && flatOptions.length > 0) {
      ev.preventDefault();
      setActiveIndex(0);
      return;
    }
    if (ev.key === "End" && flatOptions.length > 0) {
      ev.preventDefault();
      setActiveIndex(flatOptions.length - 1);
      return;
    }
    if (ev.key === "Enter" && flatOptions.length > 0) {
      ev.preventDefault();
      const idx = activeIndex >= 0 && activeIndex < flatOptions.length ? activeIndex : 0;
      const chosen = flatOptions[idx];
      openDestination(chosen.item.to, chosen.item.tenantSlug);
    }
  };

  if (!me) return null;

  const peopleOffset = 0;
  const vesselsOffset = results.people.length;
  const mooringsOffset = vesselsOffset + results.vessels.length;
  const slipsOffset = mooringsOffset + results.moorings.length;
  const permitsOffset = slipsOffset + results.slips.length;

  const activeOptionId =
    open && activeIndex >= 0 && flatOptions[activeIndex] ? `${listboxId}-opt-${activeIndex}` : undefined;

  const renderRow = (opt: FlatOption, index: number) => {
    const selected = index === activeIndex;
    const rowId = `${listboxId}-opt-${index}`;
    const item = opt.item;
    const tenantBadge =
      item.tenantName && item.tenantSlug && item.tenantSlug !== tenant?.slug ? (
        <span className="shrink-0 rounded-full border border-tideline-line bg-tideline-deep px-2 py-0.5 text-[11px] font-medium text-tideline-slate">
          {item.tenantName}
        </span>
      ) : null;

    let body: React.ReactNode;
    let footer: React.ReactNode = null;

    if (opt.kind === "person") {
      const p = opt.item;
      const contactLine = [p.email, displayPhone(p.phone)].filter(Boolean).join(" · ");
      const authSummary =
        p.authorizedContacts.length > 0
          ? p.authorizedContacts
              .map((c) => [c.name, c.role ? `(${c.role})` : "", displayPhone(c.phone) || c.email || ""].filter(Boolean).join(" "))
              .join(", ")
          : "";
      body = (
        <>
          <span className="flex flex-wrap items-center gap-2">
            <span className="truncate font-semibold text-tideline-abyss">{p.name}</span>
            {p.role === "admin" && (
              <span className="rounded-full bg-tideline-abyss/10 px-2 py-0.5 text-[11px] font-semibold text-tideline-abyss">
                Admin
              </span>
            )}
            {p.status && p.status !== "active" && (
              <span className="rounded-full bg-tideline-magenta/12 px-2 py-0.5 text-[11px] font-semibold text-tideline-magenta">
                Blocked
              </span>
            )}
            {tenantBadge}
          </span>
          {contactLine && (
            <span className="mt-0.5 block truncate text-xs text-tideline-slate tideline-tabular">{contactLine}</span>
          )}
          {authSummary && (
            <span className="mt-0.5 block truncate text-xs text-tideline-muted">
              Authorized: {authSummary}
            </span>
          )}
        </>
      );
      if (p.emergencyContactPhone || p.emergencyContactName) {
        const ecPhoneFormatted = displayPhone(p.emergencyContactPhone);
        const ecLabel = [p.emergencyContactName, ecPhoneFormatted].filter(Boolean).join(" · ");
        footer = p.emergencyContactPhone ? (
          <div className="mt-1.5">
            <a
              href={`tel:${p.emergencyContactPhone}`}
              className="tideline-tabular inline-flex min-h-8 items-center gap-1.5 rounded-full border border-tideline-magenta/35 bg-tideline-magenta/8 px-2.5 py-0.5 text-xs font-medium text-tideline-abyss transition-colors hover:bg-tideline-magenta/15 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta"
            >
              <span className="font-semibold text-tideline-magenta">Emergency</span>
              <span>{ecLabel}</span>
            </a>
          </div>
        ) : (
          <div className="mt-1.5">
            <span className="inline-flex min-h-8 items-center gap-1.5 rounded-full border border-tideline-line bg-tideline-fog px-2.5 py-0.5 text-xs font-medium text-tideline-slate">
              <span>Emergency: {ecLabel}</span>
            </span>
          </div>
        );
      }
    } else if (opt.kind === "vessel") {
      const v = opt.item;
      const subLine = [v.ownerName, displayPhone(v.ownerPhone)].filter(Boolean).join(" · ");
      body = (
        <>
          <span className="flex flex-wrap items-center gap-2">
            <span className="truncate font-semibold text-tideline-abyss">{v.name || "Unnamed vessel"}</span>
            <span className="tideline-tabular text-xs text-tideline-slate">
              {v.typeName} · {v.lengthFt} ft
            </span>
            {tenantBadge}
          </span>
          {subLine && <span className="mt-0.5 block truncate text-xs text-tideline-slate tideline-tabular">{subLine}</span>}
        </>
      );
    } else if (opt.kind === "mooring") {
      const m = opt.item;
      const subLine = [m.holderName, m.vesselName, m.permitNumber].filter(Boolean).join(" · ");
      body = (
        <>
          <span className="flex flex-wrap items-center gap-2">
            <span className="tideline-mono truncate font-semibold text-tideline-abyss">{m.label}</span>
            {statusPill(m.status)}
            {tenantBadge}
          </span>
          {subLine && <span className="mt-0.5 block truncate text-xs text-tideline-slate">{subLine}</span>}
        </>
      );
    } else if (opt.kind === "slip") {
      const s = opt.item;
      const subLine = [s.holderName, s.permitNumber].filter(Boolean).join(" · ");
      body = (
        <>
          <span className="flex flex-wrap items-center gap-2">
            <span className="tideline-mono truncate font-semibold text-tideline-abyss">{s.label}</span>
            {statusPill(s.status)}
            {tenantBadge}
          </span>
          {subLine && <span className="mt-0.5 block truncate text-xs text-tideline-slate">{subLine}</span>}
        </>
      );
    } else {
      const pm = opt.item;
      const title = pm.permitNumber || pm.permitTypeName;
      const subLine = [
        pm.permitNumber ? pm.permitTypeName : null,
        pm.holderName,
        pm.vesselName,
        pm.locationLabel,
      ]
        .filter(Boolean)
        .join(" · ");
      body = (
        <>
          <span className="flex flex-wrap items-center gap-2">
            <span className={`${pm.permitNumber ? "tideline-mono " : ""}truncate font-semibold text-tideline-abyss`}>
              {title}
            </span>
            {statusPill(pm.status)}
            {tenantBadge}
          </span>
          {subLine && <span className="mt-0.5 block truncate text-xs text-tideline-slate">{subLine}</span>}
        </>
      );
    }

    return (
      <div
        key={`${opt.kind}-${item.id}`}
        id={rowId}
        role="option"
        aria-selected={selected}
        onMouseEnter={() => setActiveIndex(index)}
        className={`flex flex-col gap-2 rounded-xl px-3 py-2.5 transition-colors sm:flex-row sm:items-center sm:justify-between sm:gap-3 ${
          selected ? "bg-tideline-fog" : "hover:bg-tideline-fog/70"
        }`}
      >
        <div className="min-w-0 flex-1">
          <button
            type="button"
            onClick={() => openDestination(item.to, item.tenantSlug)}
            className="block w-full rounded-md text-left text-sm focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta"
          >
            {body}
          </button>
          {footer}
        </div>
        <button
          type="button"
          onClick={() => openDestination(item.quickAction.to, item.tenantSlug)}
          className="inline-flex min-h-11 w-full shrink-0 items-center justify-center rounded-lg bg-tideline-magenta px-3 py-1.5 text-xs font-semibold text-white transition-colors hover:bg-tideline-magenta-hover focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta sm:min-h-9 sm:w-auto"
        >
          {item.quickAction.label}
        </button>
      </div>
    );
  };

  return (
    <>
      <button
        ref={triggerRef}
        type="button"
        onClick={() => setOpen(true)}
        aria-label="Universal search"
        aria-keyshortcuts="Meta+k Control+k"
        aria-haspopup="dialog"
        aria-expanded={open}
        className={[
          `inline-flex min-h-11 items-center gap-2 rounded-full border border-tideline-line bg-tideline-paper/90 ${
            compactOnMobile ? "px-2 sm:px-3" : "px-3"
          } py-1.5 text-sm font-medium text-tideline-slate transition-colors hover:bg-tideline-fog hover:text-tideline-abyss focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta sm:min-h-9`,
          className,
        ]
          .filter(Boolean)
          .join(" ")}
      >
        <svg
          width="16"
          height="16"
          viewBox="0 0 24 24"
          fill="none"
          stroke="currentColor"
          strokeWidth="2"
          strokeLinecap="round"
          strokeLinejoin="round"
          aria-hidden="true"
          className="shrink-0"
        >
          <circle cx="11" cy="11" r="7" />
          <path d="m20 20-3.5-3.5" />
        </svg>
        <span className={compactOnMobile ? "sr-only sm:not-sr-only" : undefined}>Search</span>
        <kbd className="tideline-mono hidden rounded border border-tideline-line bg-tideline-fog px-1.5 py-0.5 text-[11px] font-medium text-tideline-muted md:inline">
          ⌘K
        </kbd>
      </button>

      {open &&
        createPortal(
          <div
            className="tideline-surface tideline-type tideline-veil-task fixed inset-0 z-50 flex items-start justify-center p-3 pt-12 sm:p-6 sm:pt-20"
            onMouseDown={(ev) => {
              if (ev.target === ev.currentTarget) close();
            }}
          >
            <div
              role="dialog"
              aria-modal="true"
              aria-label="Universal search"
              onKeyDown={(ev) => {
                if (ev.key === "Escape") {
                  ev.preventDefault();
                  ev.stopPropagation();
                  close();
                }
              }}
              className="w-full max-w-2xl overflow-hidden rounded-2xl border border-tideline-line bg-tideline-paper text-tideline-abyss shadow-[0_20px_50px_rgba(13,27,30,0.22)]"
            >
              <div className="flex items-center gap-2 border-b border-tideline-line px-3 py-2.5 sm:px-4">
                <svg
                  width="18"
                  height="18"
                  viewBox="0 0 24 24"
                  fill="none"
                  stroke="currentColor"
                  strokeWidth="2"
                  strokeLinecap="round"
                  strokeLinejoin="round"
                  aria-hidden="true"
                  className="shrink-0 text-tideline-slate"
                >
                  <circle cx="11" cy="11" r="7" />
                  <path d="m20 20-3.5-3.5" />
                </svg>
                <input
                  ref={inputRef}
                  type="search"
                  value={query}
                  onChange={(ev) => setQuery(ev.target.value)}
                  onKeyDown={handleInputKeyDown}
                  role="combobox"
                  aria-label="Search people, vessels, moorings, slips, or permits"
                  aria-expanded={trimmedQuery.length > 0}
                  aria-controls={listboxId}
                  aria-autocomplete="list"
                  aria-activedescendant={activeOptionId}
                  placeholder="Search people, phone numbers, vessels, moorings, slips, or permits"
                  className="min-h-10 min-w-0 flex-1 bg-transparent text-sm text-tideline-abyss placeholder:text-tideline-muted focus:outline-none"
                />
                <button
                  type="button"
                  onClick={close}
                  aria-label="Close search"
                  className="inline-flex min-h-11 min-w-11 shrink-0 items-center justify-center rounded-lg border border-tideline-line bg-tideline-paper text-sm font-medium text-tideline-slate hover:bg-tideline-fog hover:text-tideline-abyss focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta sm:min-h-9 sm:min-w-9"
                >
                  ×
                </button>
              </div>

              <div
                id={listboxId}
                role="listbox"
                aria-label="Universal search results"
                className="max-h-[min(65dvh,32rem)] overflow-y-auto p-2"
              >
                {!trimmedQuery ? (
                  <div className="px-3 py-4 text-sm text-tideline-slate">
                    <p>Type a name, partial phone number, vessel, mooring, slip, or permit number.</p>
                    <p className="mt-1.5 text-xs text-tideline-muted">
                      Use arrow keys to move, Enter to open the record, and Esc to close.
                    </p>
                  </div>
                ) : loading && flatOptions.length === 0 ? (
                  <p role="status" className="px-3 py-4 text-sm text-tideline-slate">
                    Searching…
                  </p>
                ) : error ? (
                  <p role="alert" className="px-3 py-4 text-sm text-tideline-magenta">
                    Could not search records.
                  </p>
                ) : flatOptions.length === 0 ? (
                  <p className="px-3 py-4 text-sm text-tideline-slate">
                    No matching records found.
                  </p>
                ) : (
                  <div className="space-y-2">
                    {results.people.length > 0 && (
                      <div role="group" aria-labelledby={peopleHeadingId}>
                        <div
                          id={peopleHeadingId}
                          role="presentation"
                          className="px-3 pt-1 pb-1 text-xs font-semibold uppercase tracking-wide text-tideline-muted"
                        >
                          People
                        </div>
                        {results.people.map((item, idx) =>
                          renderRow({ kind: "person", item }, peopleOffset + idx),
                        )}
                      </div>
                    )}
                    {results.vessels.length > 0 && (
                      <div
                        role="group"
                        aria-labelledby={vesselsHeadingId}
                        className={results.people.length > 0 ? "border-t border-tideline-line/70 pt-2" : undefined}
                      >
                        <div
                          id={vesselsHeadingId}
                          role="presentation"
                          className="px-3 pt-1 pb-1 text-xs font-semibold uppercase tracking-wide text-tideline-muted"
                        >
                          Vessels
                        </div>
                        {results.vessels.map((item, idx) =>
                          renderRow({ kind: "vessel", item }, vesselsOffset + idx),
                        )}
                      </div>
                    )}
                    {results.moorings.length > 0 && (
                      <div
                        role="group"
                        aria-labelledby={mooringsHeadingId}
                        className={
                          results.people.length > 0 || results.vessels.length > 0
                            ? "border-t border-tideline-line/70 pt-2"
                            : undefined
                        }
                      >
                        <div
                          id={mooringsHeadingId}
                          role="presentation"
                          className="px-3 pt-1 pb-1 text-xs font-semibold uppercase tracking-wide text-tideline-muted"
                        >
                          Moorings
                        </div>
                        {results.moorings.map((item, idx) =>
                          renderRow({ kind: "mooring", item }, mooringsOffset + idx),
                        )}
                      </div>
                    )}
                    {results.slips.length > 0 && (
                      <div
                        role="group"
                        aria-labelledby={slipsHeadingId}
                        className={
                          results.people.length > 0 || results.vessels.length > 0 || results.moorings.length > 0
                            ? "border-t border-tideline-line/70 pt-2"
                            : undefined
                        }
                      >
                        <div
                          id={slipsHeadingId}
                          role="presentation"
                          className="px-3 pt-1 pb-1 text-xs font-semibold uppercase tracking-wide text-tideline-muted"
                        >
                          Slips
                        </div>
                        {results.slips.map((item, idx) =>
                          renderRow({ kind: "slip", item }, slipsOffset + idx),
                        )}
                      </div>
                    )}
                    {results.permits.length > 0 && (
                      <div
                        role="group"
                        aria-labelledby={permitsHeadingId}
                        className={
                          results.people.length > 0 ||
                          results.vessels.length > 0 ||
                          results.moorings.length > 0 ||
                          results.slips.length > 0
                            ? "border-t border-tideline-line/70 pt-2"
                            : undefined
                        }
                      >
                        <div
                          id={permitsHeadingId}
                          role="presentation"
                          className="px-3 pt-1 pb-1 text-xs font-semibold uppercase tracking-wide text-tideline-muted"
                        >
                          Permits
                        </div>
                        {results.permits.map((item, idx) =>
                          renderRow({ kind: "permit", item }, permitsOffset + idx),
                        )}
                      </div>
                    )}
                  </div>
                )}
              </div>
            </div>
          </div>,
          document.body,
        )}
    </>
  );
}
