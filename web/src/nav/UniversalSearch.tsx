import { useCallback, useEffect, useId, useRef, useState, type KeyboardEvent } from "react";
import { createPortal } from "react-dom";
import { useLocation } from "react-router";
import { useAuth } from "../auth/AuthProvider";
import { RecordGroups, RecordOptionRow, useOpenRecord, useRecordSearch } from "./recordSearch";

/**
 * UniversalSearch renders the top search trigger pill and Cmd/Ctrl+K command bar
 * for signed-in Customers, Admins, and Superusers, on pages that have no chart search box.
 * The top bar over the chart uses the one search box in `tideline/ChartSearch` instead (#843).
 */
export function UniversalSearch({
  compactOnMobile = false,
  className,
}: {
  compactOnMobile?: boolean;
  className?: string;
}) {
  const { me } = useAuth();
  const { pathname, search } = useLocation();
  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState("");
  const [activeIndex, setActiveIndex] = useState(-1);
  const triggerRef = useRef<HTMLButtonElement | null>(null);
  const inputRef = useRef<HTMLInputElement | null>(null);
  const wasOpenRef = useRef(false);
  const listboxId = useId();
  const trimmedQuery = query.trim();
  const { options: flatOptions, loading, error } = useRecordSearch(query, open && !!me);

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

  // The first result is active when results arrive.
  useEffect(() => {
    setActiveIndex(flatOptions.length > 0 ? 0 : -1);
  }, [flatOptions]);

  const openDestination = useOpenRecord(
    useCallback(() => {
      close();
      setQuery("");
    }, [close]),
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

  const activeOptionId =
    open && activeIndex >= 0 && flatOptions[activeIndex] ? `${listboxId}-opt-${activeIndex}` : undefined;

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
                  <RecordGroups
                    options={flatOptions}
                    idPrefix={listboxId}
                    renderOption={(opt, index) => (
                      <RecordOptionRow
                        key={`${opt.kind}-${opt.item.id}`}
                        opt={opt}
                        rowId={`${listboxId}-opt-${index}`}
                        selected={index === activeIndex}
                        onHover={() => setActiveIndex(index)}
                        onOpen={openDestination}
                      />
                    )}
                  />
                )}
              </div>
            </div>
          </div>,
          document.body,
        )}
    </>
  );
}
