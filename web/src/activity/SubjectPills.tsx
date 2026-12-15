import type { ReactElement } from "react";
import { Link } from "react-router";
import type { components } from "@harbor/core";
import type { ActivityItem } from "./feedState";

type TimelineEntry = components["schemas"]["TimelineEntry"];

export type SubjectKind = "person" | "vessel" | "mooring" | "permit" | "application" | "invoice" | "area";
export type SubjectScope = { kind: SubjectKind; id: string };
export type ViewerMode = "admin" | "personal";

export interface SubjectPill {
  kind: SubjectKind;
  id?: string;
  label?: string;
  link?: string;
  /** Explicit server authorization flag; false omits the pill completely. */
  authorized?: boolean;
  /** Force Geist Mono styling for identifiers; defaults on for mooring/permit/application/invoice. */
  mono?: boolean;
}

export interface ResolvedSubjectPill {
  key: string;
  kind: SubjectKind;
  kindLabel: string;
  label: string;
  to: string;
  mono: boolean;
  shape: SubjectGlyphShape;
}

type SubjectGlyphShape =
  | "circle"
  | "diamond"
  | "ring"
  | "square"
  | "hollow-diamond"
  | "bars"
  | "hexagon";

const SUBJECT_META: Readonly<Record<SubjectKind, { label: string; shape: SubjectGlyphShape; mono: boolean }>> = {
  person: { label: "Person", shape: "circle", mono: false },
  vessel: { label: "Vessel", shape: "diamond", mono: false },
  mooring: { label: "Mooring", shape: "ring", mono: true },
  permit: { label: "Permit", shape: "square", mono: true },
  application: { label: "Application", shape: "hollow-diamond", mono: true },
  invoice: { label: "Invoice", shape: "bars", mono: true },
  area: { label: "Area", shape: "hexagon", mono: false },
};

const ADMIN_ROUTE_PATTERNS: Readonly<Record<SubjectKind, RegExp>> = {
  person: /^\/console\/users\/[^/?#]+(?:[?#].*)?$/,
  vessel: /^\/console\/vessels\/[^/?#]+(?:[?#].*)?$/,
  mooring: /^\/console\/moorings\/[^/?#]+(?:[?#].*)?$/,
  permit: /^\/console\/permits\/[^/?#]+(?:[?#].*)?$/,
  application: /^\/console\/(?:applications|permits)\/[^/?#]+(?:[?#].*)?$/,
  invoice: /^\/console\/invoices\/[^/?#]+(?:[?#].*)?$/,
  area: /^\/console\/areas\/(?:mooring_field|restricted_area)\/[^/?#]+(?:[?#].*)?$/,
};

const PERSONAL_ROUTE_PATTERNS: Readonly<Record<SubjectKind, RegExp | null>> = {
  person: /^\/account(?:[?#].*)?$/,
  vessel: /^\/(?:account\/)?vessels\/[^/?#]+(?:[?#].*)?$/,
  mooring: null, // Customers have no mooring detail route.
  permit: /^\/(?:account\/)?permits\/[^/?#]+(?:[?#].*)?$/,
  application: /^\/(?:account\/)?permits\/[^/?#]+(?:[?#].*)?$/,
  invoice: /^\/invoices\/[^/?#]+(?:[?#].*)?$/,
  area: null, // Customers have no console area detail route.
};

function defaultAdminRoute(kind: SubjectKind, id: string): string {
  const safe = encodeURIComponent(id);
  switch (kind) {
    case "person":
      return `/console/users/${safe}`;
    case "vessel":
      return `/console/vessels/${safe}`;
    case "mooring":
      return `/console/moorings/${safe}`;
    case "permit":
      return `/console/permits/${safe}`;
    case "application":
      return `/console/applications/${safe}`;
    case "invoice":
      return `/console/invoices/${safe}`;
    case "area":
      return `/console/areas/mooring_field/${safe}`;
  }
}

function normalizeAdminPath(raw: string): string {
  if (raw.startsWith("/admin/")) return `/console/${raw.slice("/admin/".length)}`;
  return raw;
}

function isSafeRelativePath(path: string): boolean {
  return path.startsWith("/") && !path.startsWith("//") && !path.includes("://");
}

function routeTailId(path: string): string {
  const clean = path.split(/[?#]/, 1)[0] ?? "";
  const parts = clean.split("/").filter(Boolean);
  return parts.at(-1) ?? "";
}

/**
 * Authorize and normalize a subject link for the active viewer mode.
 * Returns null when the record is hidden, denied, or outside the viewer's area.
 */
export function subjectRoute(pill: SubjectPill, mode: ViewerMode): string | null {
  if (pill.authorized === false) return null;

  if (pill.link !== undefined) {
    const trimmed = pill.link.trim();
    if (!trimmed || !isSafeRelativePath(trimmed)) return null;
    if (mode === "admin") {
      const normalized = normalizeAdminPath(trimmed);
      return ADMIN_ROUTE_PATTERNS[pill.kind].test(normalized) ? normalized : null;
    }
    if (trimmed.startsWith("/console/") || trimmed.startsWith("/admin/")) return null;
    const pattern = PERSONAL_ROUTE_PATTERNS[pill.kind];
    return pattern ? pattern.test(trimmed) ? trimmed : null : null;
  }

  // Personal mode never synthesizes a link without an explicit authorized Customer route.
  if (mode !== "admin") return null;

  const id = pill.id?.trim();
  if (!id || id.includes("/") || id.includes("..")) return null;
  const candidate = defaultAdminRoute(pill.kind, id);
  return ADMIN_ROUTE_PATTERNS[pill.kind].test(candidate) ? candidate : null;
}

function isOmittedByScope(
  pill: SubjectPill,
  to: string,
  scope?: SubjectScope,
  omitIds?: Partial<Record<SubjectKind, readonly string[]>>,
): boolean {
  const id = pill.id?.trim() ?? "";
  const tail = routeTailId(to);

  if (scope) {
    const matchesSameKind = pill.kind === scope.kind;
    const matchesPermitPair =
      (scope.kind === "permit" && pill.kind === "application") ||
      (scope.kind === "application" && pill.kind === "permit");
    if ((matchesSameKind || matchesPermitPair) && scope.id && (id === scope.id || tail === scope.id)) {
      return true;
    }
  }

  const blocked = omitIds?.[pill.kind];
  if (blocked?.length) {
    if ((id && blocked.includes(id)) || (tail && blocked.includes(tail))) {
      return true;
    }
  }
  return false;
}

/**
 * Filter, authorize, and deduplicate subject pills for rendering.
 */
export function filterVisibleSubjects(
  subjects: readonly SubjectPill[],
  options: {
    mode?: ViewerMode;
    scope?: SubjectScope;
    omitIds?: Partial<Record<SubjectKind, readonly string[]>>;
  } = {},
): ResolvedSubjectPill[] {
  const mode = options.mode ?? "admin";
  const seen = new Set<string>();
  const out: ResolvedSubjectPill[] = [];

  for (const pill of subjects) {
    const to = subjectRoute(pill, mode);
    if (!to) continue;
    if (isOmittedByScope(pill, to, options.scope, options.omitIds)) continue;

    const dedupeKey = `${pill.kind}:${pill.id?.trim() || to}`;
    if (seen.has(dedupeKey)) continue;
    seen.add(dedupeKey);

    const meta = SUBJECT_META[pill.kind];
    out.push({
      key: dedupeKey,
      kind: pill.kind,
      kindLabel: meta.label,
      label: pill.label?.trim() ?? "",
      to,
      mono: pill.mono ?? meta.mono,
      shape: meta.shape,
    });
  }

  return out;
}

function stringDetail(detail: Record<string, unknown>, ...keys: string[]): string {
  for (const k of keys) {
    const v = detail[k];
    if (typeof v === "string" && v.trim()) return v.trim();
  }
  return "";
}

function isKindLink(link: string, kind: SubjectKind): boolean {
  const normalized = normalizeAdminPath(link.trim());
  return ADMIN_ROUTE_PATTERNS[kind].test(normalized);
}

/**
 * Build subject pills from a Logbook ActivityItem without revealing hidden or denied links.
 */
export function activityItemSubjects(item: ActivityItem): SubjectPill[] {
  const detail = (item.detail ?? {}) as Record<string, unknown>;
  const impersonatedUserId = stringDetail(detail, "impersonatedUserId");
  const impersonatedName = stringDetail(detail, "impersonatedName");
  const mooringLabel = stringDetail(detail, "mooringLabel", "mooringName", "label");
  const permitLabel = stringDetail(detail, "permitNumber", "permitLabel");
  const appLabel = stringDetail(detail, "reference", "applicationReference", "permitNumber");
  const invoiceLabel = stringDetail(detail, "reference", "invoiceReference");

  const fieldId = stringDetail(detail, "fieldId");
  const areaDetailId = stringDetail(detail, "areaId");

  const labelFor = (kind: SubjectKind, id: string): string => {
    switch (kind) {
      case "person":
        if (id && id === item.subjectUserId && item.subjectName) return item.subjectName;
        if (id && id === item.actorUserId && item.actorName) return item.actorName;
        if (id && id === impersonatedUserId && impersonatedName) return impersonatedName;
        return "";
      case "vessel":
        if (id && id === item.vesselId && item.vesselName) return item.vesselName;
        return stringDetail(detail, "vesselName");
      case "mooring":
        return mooringLabel;
      case "permit":
        return permitLabel;
      case "application":
        return appLabel;
      case "invoice":
        return invoiceLabel;
      case "area":
        return stringDetail(detail, "areaName", "fieldName", "name");
    }
  };

  if (Array.isArray(item.subjects)) {
    return item.subjects.map((s) => {
      const explicitLink = s.link;
      // An explicitly empty link from the server means the viewer has no authorized link.
      const hidden = explicitLink !== undefined && explicitLink.trim() === "";
      return {
        kind: s.kind,
        id: s.id,
        label: hidden ? undefined : labelFor(s.kind, s.id),
        link: explicitLink,
        authorized: hidden ? false : undefined,
      };
    });
  }

  const pills: SubjectPill[] = [];
  if (item.subjectUserId) {
    pills.push({ kind: "person", id: item.subjectUserId, label: item.subjectName });
  }
  if (item.actorUserId && item.actorUserId !== item.subjectUserId) {
    pills.push({ kind: "person", id: item.actorUserId, label: item.actorName });
  }
  if (
    impersonatedUserId &&
    impersonatedUserId !== item.subjectUserId &&
    impersonatedUserId !== item.actorUserId
  ) {
    pills.push({ kind: "person", id: impersonatedUserId, label: impersonatedName });
  }
  if (item.vesselId) {
    pills.push({ kind: "vessel", id: item.vesselId, label: item.vesselName });
  }
  if (item.mooringId) {
    pills.push({ kind: "mooring", id: item.mooringId, label: mooringLabel });
  }
  if (item.permitId) {
    pills.push({
      kind: "permit",
      id: item.permitId,
      label: permitLabel,
      link: item.link && isKindLink(item.link, "permit") ? item.link : undefined,
    });
  }
  if (item.applicationId && !item.permitId) {
    pills.push({
      kind: "application",
      id: item.applicationId,
      label: appLabel,
      link: item.link && isKindLink(item.link, "application") ? item.link : undefined,
    });
  }
  if (item.invoiceId) {
    pills.push({
      kind: "invoice",
      id: item.invoiceId,
      label: invoiceLabel,
      link: item.link && isKindLink(item.link, "invoice") ? item.link : undefined,
    });
  }
  if (fieldId) {
    pills.push({
      kind: "area",
      id: fieldId,
      label: stringDetail(detail, "fieldName", "areaName", "name"),
      link: `/console/areas/mooring_field/${encodeURIComponent(fieldId)}`,
    });
  } else if (areaDetailId) {
    pills.push({
      kind: "area",
      id: areaDetailId,
      label: stringDetail(detail, "areaName", "name"),
      link: `/console/areas/restricted_area/${encodeURIComponent(areaDetailId)}`,
    });
  }
  return pills;
}

/**
 * Build subject pills from a Vessel timeline application or permit entry.
 */
export function timelineEntrySubjects(
  entry: Pick<
    TimelineEntry,
    "kind" | "applicationId" | "permitId" | "permitNumber" | "reference" | "typeName" | "link"
  >,
): SubjectPill[] {
  if (entry.kind !== "application" && entry.kind !== "permit") return [];
  const kind: SubjectKind = entry.kind === "permit" ? "permit" : "application";
  const id = entry.permitId || entry.applicationId || entry.permitNumber || entry.reference;
  const label = entry.permitNumber || entry.reference || entry.typeName || undefined;
  const hidden = entry.link !== undefined && entry.link.trim() === "";
  if (hidden || (!entry.link && !id)) return [];
  return [{ kind, id, label, link: entry.link }];
}

const GLYPH_SVG: Readonly<Record<SubjectGlyphShape, () => ReactElement>> = {
  circle: () => <circle cx={6} cy={6} r={3.5} fill="currentColor" />,
  diamond: () => (
    <polygon
      points="6,1.5 10.5,6 6,10.5 1.5,6"
      fill="none"
      stroke="currentColor"
      strokeWidth={1.5}
    />
  ),
  ring: () => (
    <>
      <circle cx={6} cy={6} r={4} fill="none" stroke="currentColor" strokeWidth={1.4} />
      <circle cx={6} cy={6} r={1.4} fill="currentColor" />
    </>
  ),
  square: () => (
    <rect
      x={2}
      y={2}
      width={8}
      height={8}
      rx={1.5}
      fill="none"
      stroke="currentColor"
      strokeWidth={1.4}
    />
  ),
  "hollow-diamond": () => (
    <>
      <polygon
        points="6,1.5 10.5,6 6,10.5 1.5,6"
        fill="none"
        stroke="currentColor"
        strokeWidth={1.4}
      />
      <circle cx={6} cy={6} r={1.2} fill="currentColor" />
    </>
  ),
  bars: () => (
    <>
      <rect
        x={2}
        y={1.5}
        width={8}
        height={9}
        rx={1}
        fill="none"
        stroke="currentColor"
        strokeWidth={1.3}
      />
      <line x1={4} y1={4.5} x2={8} y2={4.5} stroke="currentColor" strokeWidth={1.2} />
      <line x1={4} y1={7.5} x2={8} y2={7.5} stroke="currentColor" strokeWidth={1.2} />
    </>
  ),
  hexagon: () => (
    <polygon
      points="6,1.5 9.9,3.75 9.9,8.25 6,10.5 2.1,8.25 2.1,3.75"
      fill="none"
      stroke="currentColor"
      strokeWidth={1.35}
    />
  ),
};

export interface SubjectPillsProps {
  subjects: readonly SubjectPill[];
  mode?: ViewerMode;
  scope?: SubjectScope;
  omitIds?: Partial<Record<SubjectKind, readonly string[]>>;
  className?: string;
}

/**
 * Shared Tideline subject-pill strip for Logbook, VesselHistory, and RecordHistory.
 * Renders only authorized links outside the active page scope and returns null when empty.
 */
export function SubjectPills({
  subjects,
  mode = "admin",
  scope,
  omitIds,
  className,
}: SubjectPillsProps) {
  const visible = filterVisibleSubjects(subjects, { mode, scope, omitIds });
  if (visible.length === 0) return null;

  return (
    <div
      className={["tideline-type flex min-w-0 flex-wrap items-center gap-1.5", className]
        .filter(Boolean)
        .join(" ")}
      data-subject-pills="true"
    >
      {visible.map((pill) => (
        <Link
          key={pill.key}
          to={pill.to}
          title={pill.label ? `${pill.kindLabel}: ${pill.label}` : pill.kindLabel}
          className="inline-flex max-w-full min-w-0 items-center gap-1.5 rounded-full border border-tideline-line bg-tideline-paper px-2.5 py-0.5 text-xs text-tideline-abyss transition-colors hover:border-tideline-slate hover:bg-tideline-fog focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta motion-reduce:transition-none"
        >
          <svg
            aria-hidden="true"
            focusable="false"
            viewBox="0 0 12 12"
            width={12}
            height={12}
            className="shrink-0 text-tideline-slate"
            data-subject-kind={pill.kind}
            data-glyph-shape={pill.shape}
          >
            {GLYPH_SVG[pill.shape]()}
          </svg>
          <span className="shrink-0 text-tideline-muted">{pill.kindLabel}</span>
          {pill.label && (
            <>
              <span aria-hidden="true" className="shrink-0 text-tideline-muted">
                ·
              </span>
              <span
                className={
                  pill.mono
                    ? "min-w-0 truncate tideline-mono font-medium text-tideline-abyss"
                    : "min-w-0 truncate font-medium text-tideline-abyss"
                }
              >
                {pill.label}
              </span>
            </>
          )}
        </Link>
      ))}
    </div>
  );
}
