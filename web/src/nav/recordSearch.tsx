import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { useInRouterContext, useNavigate, type NavigateFunction } from "react-router";
import type { components } from "@harbor/core";
import { clientFor } from "../auth/csrf";
import { formatPhone } from "../lib/phone";
import { useTenant } from "../tenant/TenantThemeProvider";
import { contextHref, switchContext } from "../tenant/context";
import { StateGlyph, stateForDomainStatus } from "../tideline/StateGlyph";

export type SearchResult = components["schemas"]["SearchResult"];
type SearchPersonItem = components["schemas"]["SearchPersonItem"];
type SearchVesselItem = components["schemas"]["SearchVesselItem"];
type SearchMooringItem = components["schemas"]["SearchMooringItem"];
type SearchSlipItem = components["schemas"]["SearchSlipItem"];
type SearchPermitItem = components["schemas"]["SearchPermitItem"];

export type RecordOption =
  | { kind: "person"; item: SearchPersonItem }
  | { kind: "vessel"; item: SearchVesselItem }
  | { kind: "mooring"; item: SearchMooringItem }
  | { kind: "slip"; item: SearchSlipItem }
  | { kind: "permit"; item: SearchPermitItem };

const SEARCH_DEBOUNCE_MS = 150;

export const EMPTY_RECORD_RESULT: SearchResult = {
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
 * Searches the records of the signed-in person's towns (`GET /search`): people, vessels, moorings, slips
 * and permits. The query waits SEARCH_DEBOUNCE_MS after the last key. Shared by the one search box in the
 * top bar (`tideline/ChartSearch`) and the Cmd/Ctrl+K command bar (`UniversalSearch`).
 */
export function useRecordSearch(query: string, enabled: boolean) {
  const tenant = useTenant();
  const trimmedQuery = query.trim();
  const [results, setResults] = useState<SearchResult>(EMPTY_RECORD_RESULT);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState(false);
  const requestSeqRef = useRef(0);

  useEffect(() => {
    if (!enabled) return;
    const seq = ++requestSeqRef.current;
    if (!trimmedQuery) {
      setResults(EMPTY_RECORD_RESULT);
      setLoading(false);
      setError(false);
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
        })
        .catch(() => {
          if (controller.signal.aborted || seq !== requestSeqRef.current) return;
          setResults(EMPTY_RECORD_RESULT);
          setLoading(false);
          setError(true);
        });
    }, SEARCH_DEBOUNCE_MS);

    return () => {
      window.clearTimeout(timer);
      controller.abort();
    };
  }, [enabled, tenant?.slug, trimmedQuery]);

  const options = useMemo<RecordOption[]>(() => flattenRecordResults(results), [results]);
  return { results, options, loading, error };
}

/** Lists the record results in display order: people, vessels, moorings, slips, permits. */
export function flattenRecordResults(results: SearchResult): RecordOption[] {
  const out: RecordOption[] = [];
  for (const item of results.people) out.push({ kind: "person", item });
  for (const item of results.vessels) out.push({ kind: "vessel", item });
  for (const item of results.moorings) out.push({ kind: "mooring", item });
  for (const item of results.slips) out.push({ kind: "slip", item });
  for (const item of results.permits) out.push({ kind: "permit", item });
  return out;
}

/** Returns a function that opens a record, and moves to the record's town first when it is another town. */
export function useOpenRecord(beforeOpen?: () => void) {
  // ChartSearch also renders outside a router (its unit tests, chart-only pages). There the records are off
  // and nothing opens. The router context never changes for a mounted component, so the hook order is stable.
  const navigate: NavigateFunction | null = useInRouterContext() ? useNavigate() : null;
  const tenant = useTenant();
  return useCallback(
    (to: string, tenantSlug?: string | null) => {
      beforeOpen?.();
      if (tenantSlug && tenantSlug !== tenant?.slug) {
        switchContext(contextHref(tenantSlug, to));
        return;
      }
      navigate?.(to);
    },
    [beforeOpen, navigate, tenant?.slug],
  );
}

const RECORD_GROUP_LABELS: Record<RecordOption["kind"], string> = {
  person: "People",
  vessel: "Vessels",
  mooring: "Moorings",
  slip: "Slips",
  permit: "Permits",
};

/**
 * Renders record options in labelled groups. `startIndex` is the index of the first record option in the
 * listbox, so the groups can follow other options in one keyboard order.
 */
export function RecordGroups({
  options,
  idPrefix,
  startIndex = 0,
  labels = RECORD_GROUP_LABELS,
  headingClassName = "px-3 pt-1 pb-1 text-xs font-semibold uppercase tracking-wide text-tideline-muted",
  separate = false,
  renderOption,
}: {
  options: readonly RecordOption[];
  idPrefix: string;
  startIndex?: number;
  labels?: Record<RecordOption["kind"], string>;
  headingClassName?: string;
  /** Draws a line above the first group, for groups that follow other options. */
  separate?: boolean;
  renderOption: (opt: RecordOption, index: number) => ReactNode;
}) {
  const groups: { kind: RecordOption["kind"]; items: { opt: RecordOption; index: number }[] }[] = [];
  options.forEach((opt, i) => {
    const last = groups[groups.length - 1];
    if (last && last.kind === opt.kind) last.items.push({ opt, index: startIndex + i });
    else groups.push({ kind: opt.kind, items: [{ opt, index: startIndex + i }] });
  });
  return (
    <>
      {groups.map((g, gi) => (
        <div
          key={g.kind}
          role="group"
          aria-labelledby={`${idPrefix}-${g.kind}`}
          className={gi > 0 || separate ? "mt-1 border-t border-tideline-line/70 pt-2" : undefined}
        >
          <div id={`${idPrefix}-${g.kind}`} role="presentation" className={headingClassName}>
            {labels[g.kind]}
          </div>
          {g.items.map(({ opt, index }) => renderOption(opt, index))}
        </div>
      ))}
    </>
  );
}

/** One record result: the record button, its details, and its quick action. */
export function RecordOptionRow({
  opt,
  rowId,
  selected,
  onHover,
  onOpen,
}: {
  opt: RecordOption;
  rowId: string;
  selected: boolean;
  onHover: () => void;
  onOpen: (to: string, tenantSlug?: string | null) => void;
}) {
  const tenant = useTenant();
  const item = opt.item;
  const tenantBadge =
    item.tenantName && item.tenantSlug && item.tenantSlug !== tenant?.slug ? (
      <span className="shrink-0 rounded-full border border-tideline-line bg-tideline-deep px-2 py-0.5 text-[11px] font-medium text-tideline-slate">
        {item.tenantName}
      </span>
    ) : null;

  let body: ReactNode;
  let footer: ReactNode = null;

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
      id={rowId}
      role="option"
      aria-selected={selected}
      onMouseEnter={onHover}
      className={`flex flex-col gap-2 rounded-xl px-3 py-2.5 transition-colors sm:flex-row sm:items-center sm:justify-between sm:gap-3 ${
        selected ? "bg-tideline-fog" : "hover:bg-tideline-fog/70"
      }`}
    >
      <div className="min-w-0 flex-1">
        <button
          type="button"
          onClick={() => onOpen(item.to, item.tenantSlug)}
          className="block w-full rounded-md text-left text-sm focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta"
        >
          {body}
        </button>
        {footer}
      </div>
      <button
        type="button"
        onClick={() => onOpen(item.quickAction.to, item.tenantSlug)}
        className="inline-flex min-h-11 w-full shrink-0 items-center justify-center rounded-lg bg-tideline-magenta px-3 py-1.5 text-xs font-semibold text-white transition-colors hover:bg-tideline-magenta-hover focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta sm:min-h-9 sm:w-auto"
      >
        {item.quickAction.label}
      </button>
    </div>
  );
}
