import { useCallback, useEffect, useRef, useState } from "react";
import type { components } from "@harbor/core";
import {
  GROUP_LABELS,
  formatCheckedDate,
  formatFactValue,
  formatQualifiers,
  type AuthorityFieldValueType,
} from "../authorities/factFormat";
import { formatPhone } from "../lib/phone";
import { ContextLink } from "../tenant/ContextLink";
import { contextHref } from "../tenant/context";
import { useAutosave } from "../lib/useAutosave";
import { useBottomSheetObstacle } from "../lib/cornerInset";
import { FieldError, fieldBorder, useFormErrors } from "../lib/formErrors";
import type { MapData } from "../map/useMapData";
import { SaveStatus } from "../ui/SaveStatus";
import { AuthorityLogo } from "./AuthorityLogo";
import { StateGlyph } from "./StateGlyph";

export type TownPublicFacts = components["schemas"]["TownPublicFactsResponse"];
export type TownPublicFact = components["schemas"]["TownPublicFact"];

/**
 * Town metadata from GeoJSON town properties or a harbor selection.
 */
export interface TownSheetTown {
  geoid?: string;
  name: string;
  state?: string;
  censusKind?: string;
  center?: [number, number];
  suggestedSlug?: string;
  slug?: string;
  municipality?: string;
  color?: string;
  logoUrl?: string;
  website?: string;
  hidden?: boolean;
  vhfChannel?: string;
  season?: string;
  description?: string;
  waitlistCount?: number;
  permitsDisabled?: boolean;
  townSheetDisabled?: boolean;
}

/**
 * Harbor map payload read by TownSheet for mooring counts and public details.
 * Compatible with MapData from web/src/map/useMapData.ts.
 */
export interface TownSheetHarborData {
  settings?: MapData["settings"];
  harbors?: unknown;
  moorings?: unknown;
  mooringFields?: unknown;
  waitlistCount?: number;
}

export interface TownSheetProps {
  town: TownSheetTown;
  harborData?: TownSheetHarborData | null;
  loadingHarbor?: boolean;
  publicFacts?: TownPublicFacts | null;
  loadingFacts?: boolean;
  factsError?: string | null;
  onRetryFacts?: () => void;
  onClose: () => void;
  onShowMoorings?: (slug: string) => void;
  canManage?: boolean;
  superAdmin?: boolean;
  curationBusy?: boolean;
  onAddToPierKeeper?: (town: TownSheetTown) => void;
  onSetHidden?: (town: TownSheetTown, hidden: boolean) => void;
  onSetWebsite?: (
    town: TownSheetTown,
    website: string,
  ) => Promise<{ ok: boolean; error?: string; fieldError?: string }>;
  className?: string;
}

const STATE_NAMES: Record<string, string> = {
  CT: "Connecticut",
  MA: "Massachusetts",
  ME: "Maine",
  NH: "New Hampshire",
  RI: "Rhode Island",
  VT: "Vermont",
};

const MUNICIPAL_KINDS = new Set([
  "town",
  "city",
  "plantation",
  "borough",
  "village",
]);

const PRIMARY_CTA_CLASS =
  "flex min-h-11 w-full items-center justify-center rounded-xl bg-tideline-magenta px-4 py-2.5 text-sm font-semibold text-white transition-colors hover:bg-tideline-magenta-hover focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta motion-reduce:transition-none";

const SECONDARY_CTA_CLASS =
  "flex min-h-11 w-full items-center justify-center rounded-xl border border-tideline-line bg-tideline-paper/75 px-4 py-2.5 text-sm font-semibold text-tideline-abyss transition-colors hover:bg-tideline-paper focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta motion-reduce:transition-none";

/**
 * Return a normalized http or https URL string, or null for any other protocol.
 */
export function safeWebsiteUrl(raw?: string): string | null {
  if (typeof raw !== "string") return null;
  const trimmed = raw.trim();
  if (!trimmed) return null;
  try {
    const parsed = new URL(trimmed);
    if (parsed.protocol !== "http:" && parsed.protocol !== "https:") {
      return null;
    }
    return parsed.href;
  } catch {
    return null;
  }
}

interface MooringFeatureLike {
  properties?: {
    available?: unknown;
    status?: unknown;
  } | null;
}

function featureCount(collection: unknown): number {
  const features = (collection as { features?: unknown } | undefined)?.features;
  return Array.isArray(features) ? features.length : 0;
}

function computeMooringCounts(harborData?: TownSheetHarborData | null): {
  total: number;
  open: number;
} {
  const collection = harborData?.moorings as { features?: unknown } | undefined;
  const features = Array.isArray(collection?.features)
    ? (collection.features as MooringFeatureLike[])
    : [];

  let open = 0;
  for (const feature of features) {
    const props = feature?.properties;
    const isAvailable =
      props?.available === true ||
      (typeof props?.status === "string" &&
        props.status.toLowerCase() === "available");
    if (isAvailable) open += 1;
  }

  return { total: features.length, open };
}

function extractHarborNames(harbors: unknown, displayTitle: string): string[] {
  const features = (harbors as { features?: unknown } | undefined)?.features;
  if (!Array.isArray(features)) return [];
  const titleLower = displayTitle.trim().toLowerCase();
  const seen = new Set<string>();
  const names: string[] = [];
  for (const feature of features) {
    const raw = (feature as { properties?: { name?: unknown } } | null)
      ?.properties?.name;
    if (typeof raw !== "string") continue;
    const trimmed = raw.trim();
    if (!trimmed) continue;
    const lower = trimmed.toLowerCase();
    if (titleLower.includes(lower) || seen.has(lower)) continue;
    seen.add(lower);
    names.push(trimmed);
  }
  return names;
}

function formatSeason(raw?: string): string | null {
  const trimmed = raw?.trim();
  if (!trimmed) return null;
  return /^season\b/i.test(trimmed) ? trimmed : `Season ${trimmed}`;
}

function formatVhfChannel(raw: string): string {
  const trimmed = raw.trim();
  return /^vhf\b/i.test(trimmed) ? trimmed : `VHF Ch ${trimmed}`;
}

function formatMunicipalityFact(town: TownSheetTown): string {
  const abbr = town.state?.trim().toUpperCase() ?? "";
  const stateFull = STATE_NAMES[abbr] ?? town.state?.trim() ?? "";
  const suffix = stateFull ? `, ${stateFull}` : "";
  const rawKind = town.censusKind?.trim();
  if (!rawKind) return `${town.name}${suffix}`;
  const lower = rawKind.toLowerCase();
  if (MUNICIPAL_KINDS.has(lower)) {
    const label = lower.charAt(0).toUpperCase() + lower.slice(1);
    return `${label} of ${town.name}${suffix}`;
  }
  return `${town.name} (${rawKind})${suffix}`;
}

function formatCoordinates([lng, lat]: [number, number]): string {
  const latDir = lat >= 0 ? "N" : "S";
  const lngDir = lng >= 0 ? "E" : "W";
  return `${Math.abs(lat).toFixed(4)}° ${latDir}, ${Math.abs(lng).toFixed(4)}° ${lngDir}`;
}

type PublicFactGroupKey =
  | "moorings"
  | "slips"
  | "transient"
  | "launchRamp"
  | "office"
  | "links";

const PUBLIC_GROUP_SPECS: ReadonlyArray<{
  key: PublicFactGroupKey;
  label: string;
}> = [
  { key: "moorings", label: GROUP_LABELS.moorings },
  { key: "slips", label: GROUP_LABELS.slips },
  { key: "transient", label: GROUP_LABELS.transient },
  { key: "launchRamp", label: GROUP_LABELS.launch_ramp },
  { key: "office", label: GROUP_LABELS.office },
  { key: "links", label: GROUP_LABELS.links },
];

const PUBLIC_LINK_LABELS: Readonly<Record<string, string>> = {
  "office.official_website": "Town website",
  "office.harbor_page": "Harbor page",
  "moorings.application_link": "Mooring application",
  "moorings.waitlist_link": "Mooring waitlist",
  "moorings.waitlist_standings_link": "Mooring waitlist standings",
  "moorings.fees_link": "Mooring fees",
  "slips.application_link": "Slip application",
  "slips.waitlist_link": "Slip waitlist",
  "slips.waitlist_standings_link": "Slip waitlist standings",
  "slips.fees_link": "Slip fees",
  "transient.booking_link": "Reserve a transient berth",
  "launch_ramp.link": "Launch ramp information",
  "links.regulations": "Harbor regulations",
  "links.forms": "Harbor forms",
};

function cleanPublicLinkLabel(fieldKey: string, label: string): string {
  if (PUBLIC_LINK_LABELS[fieldKey]) return PUBLIC_LINK_LABELS[fieldKey];
  const trimmed = label.trim();
  if (/ link$/i.test(trimmed) && trimmed.length > 5) {
    return trimmed.slice(0, -5).trim();
  }
  return trimmed || fieldKey;
}

function safeTelHref(raw: string): string | null {
  const cleaned = raw.trim().replace(/[^+\d]/g, "");
  const digitCount = cleaned.replace(/\D/g, "").length;
  if (digitCount < 7) return null;
  return `tel:${cleaned}`;
}

function safeMailtoHref(raw: string): string | null {
  const trimmed = raw.trim();
  if (
    !trimmed ||
    trimmed.length > 320 ||
    /[\s<>]/.test(trimmed) ||
    !trimmed.includes("@")
  ) {
    return null;
  }
  return `mailto:${trimmed}`;
}

function isRenderablePublicFact(fact: TownPublicFact): boolean {
  if (fact.valueType === "link") {
    return typeof fact.value === "string" && safeWebsiteUrl(fact.value) !== null;
  }
  return true;
}

function QualifierChips({ qualifiers }: { qualifiers: string[] }) {
  if (qualifiers.length === 0) return null;
  return (
    <div className="mt-1 flex flex-wrap gap-1">
      {qualifiers.map((q) => (
        <span
          key={q}
          className="rounded-full bg-tideline-fog px-2 py-0.5 text-[10px] font-medium text-tideline-slate"
        >
          {q}
        </span>
      ))}
    </div>
  );
}

function PublicFactRow({ fact }: { fact: TownPublicFact }) {
  const qualifiers = formatQualifiers(fact.qualifiers);

  if (fact.valueType === "link") {
    const href = safeWebsiteUrl(
      typeof fact.value === "string" ? fact.value : undefined,
    );
    if (!href) return null;
    const linkLabel = cleanPublicLinkLabel(fact.fieldKey, fact.label);
    return (
      <li className="px-3 py-2">
        <a
          href={href}
          target="_blank"
          rel="noopener noreferrer"
          className="flex min-h-7 items-center justify-between gap-2 text-xs font-semibold text-tideline-abyss transition-colors hover:text-tideline-magenta-hover focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta"
        >
          <span>{linkLabel}</span>
          <span aria-hidden="true" className="shrink-0 text-tideline-muted">
            ↗
          </span>
        </a>
        <QualifierChips qualifiers={qualifiers} />
      </li>
    );
  }

  if (fact.valueType === "rate") {
    const summaryText =
      fact.summary?.trim() ||
      formatFactValue("rate", fact.value, fact.unit);
    return (
      <li className="px-3 py-2">
        <p className="tideline-tabular text-xs font-semibold text-tideline-abyss">
          {summaryText}
        </p>
        <QualifierChips qualifiers={qualifiers} />
      </li>
    );
  }

  if (fact.valueType === "phone") {
    const rawPhone =
      typeof fact.value === "string" ? fact.value : String(fact.value ?? "");
    const formatted =
      formatPhone(rawPhone) || formatFactValue("phone", fact.value, fact.unit);
    const telHref = safeTelHref(rawPhone);
    return (
      <li className="px-3 py-2">
        <p className="text-[11px] font-medium text-tideline-muted">
          {fact.label}
        </p>
        {telHref ? (
          <a
            href={telHref}
            className="tideline-tabular mt-0.5 inline-block text-xs font-semibold text-tideline-abyss underline-offset-2 hover:text-tideline-magenta-hover hover:underline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta"
          >
            {formatted}
          </a>
        ) : (
          <p className="tideline-tabular mt-0.5 text-xs font-semibold text-tideline-abyss">
            {formatted}
          </p>
        )}
        <QualifierChips qualifiers={qualifiers} />
      </li>
    );
  }

  if (fact.valueType === "email") {
    const rawEmail = typeof fact.value === "string" ? fact.value.trim() : "";
    const mailHref = safeMailtoHref(rawEmail);
    return (
      <li className="px-3 py-2">
        <p className="text-[11px] font-medium text-tideline-muted">
          {fact.label}
        </p>
        {mailHref ? (
          <a
            href={mailHref}
            className="mt-0.5 inline-block break-all text-xs font-semibold text-tideline-abyss underline-offset-2 hover:text-tideline-magenta-hover hover:underline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta"
          >
            {rawEmail}
          </a>
        ) : (
          <p className="mt-0.5 break-all text-xs font-semibold text-tideline-abyss">
            {formatFactValue("email", fact.value, fact.unit)}
          </p>
        )}
        <QualifierChips qualifiers={qualifiers} />
      </li>
    );
  }

  const formatted = formatFactValue(
    fact.valueType as AuthorityFieldValueType,
    fact.value,
    fact.unit,
  );
  const isMono = fact.fieldKey === "office.vhf_channels";
  const isTabular =
    fact.valueType === "number" || fact.valueType === "date_range";

  return (
    <li className="px-3 py-2">
      <p className="text-[11px] font-medium text-tideline-muted">
        {fact.label}
      </p>
      <p
        className={[
          "mt-0.5 break-words text-xs font-semibold text-tideline-abyss",
          isMono ? "tideline-mono" : "",
          isTabular ? "tideline-tabular" : "",
        ]
          .filter(Boolean)
          .join(" ")}
      >
        {formatted}
      </p>
      <QualifierChips qualifiers={qualifiers} />
    </li>
  );
}

function TownWebsiteEditor({
  town,
  onSetWebsite,
}: {
  town: TownSheetTown;
  onSetWebsite: NonNullable<TownSheetProps["onSetWebsite"]>;
}) {
  const [value, setValue] = useState(town.website ?? "");
  const valueRef = useRef(value);
  const prevPropRef = useRef(town.website ?? "");
  const { errors, setErrors, setFieldError, clearField } = useFormErrors();

  const validateWebsite = useCallback(() => {
    const trimmed = valueRef.current.trim();
    return trimmed === "" || safeWebsiteUrl(trimmed) !== null;
  }, []);

  const autosave = useAutosave({
    save: async () => {
      const res = await onSetWebsite(town, valueRef.current.trim());
      if (!res.ok) {
        if (res.fieldError) {
          setFieldError("website", res.fieldError);
        }
        return { ok: false, error: res.error };
      }
      clearField("website");
      return { ok: true };
    },
    validate: validateWebsite,
  });

  useEffect(() => {
    const nextProp = town.website ?? "";
    if (nextProp !== prevPropRef.current) {
      prevPropRef.current = nextProp;
      if (valueRef.current.trim() !== nextProp) {
        setValue(nextProp);
        valueRef.current = nextProp;
      }
      setErrors({});
    }
  }, [town.website, setErrors]);

  return (
    <div className="mb-1 space-y-1">
      <label className="block text-xs font-medium text-tideline-slate">
        Town website
        <input
          type="url"
          value={value}
          placeholder="https://www.chatham-ma.gov"
          className={`mt-1 w-full rounded-lg border bg-tideline-paper/90 px-2.5 py-1.5 text-xs font-normal text-tideline-abyss ${fieldBorder(errors.website)}`}
          onChange={(e) => {
            const next = e.target.value;
            setValue(next);
            valueRef.current = next;
            const trimmed = next.trim();
            if (trimmed && safeWebsiteUrl(trimmed) === null) {
              setFieldError(
                "website",
                "Enter the full address of the website, for example https://www.chatham-ma.gov.",
              );
              return;
            }
            clearField("website");
            autosave.schedule();
          }}
          onBlur={() => void autosave.flush()}
        />
      </label>
      <FieldError msg={errors.website} />
      <SaveStatus
        status={autosave.status}
        error={autosave.error}
        onRetry={() => void autosave.retry()}
      />
    </div>
  );
}

/**
 * Depth 1 Clear glass sheet that summarizes an active or listed harbor on the chart.
 */
export function TownSheet({
  town,
  harborData,
  loadingHarbor = false,
  publicFacts = null,
  loadingFacts = false,
  factsError = null,
  onRetryFacts,
  onClose,
  onShowMoorings,
  canManage = false,
  superAdmin = false,
  curationBusy = false,
  onAddToPierKeeper,
  onSetHidden,
  onSetWebsite,
  className,
}: TownSheetProps) {
  const sectionRef = useRef<HTMLElement | null>(null);
  useBottomSheetObstacle(sectionRef);
  const displayTitle = town.municipality?.trim() || town.name;
  const slug = town.slug?.trim() || "";
  const isActive = slug.length > 0;
  const townColor = town.color?.trim() || undefined;
  const stateAbbr = town.state?.trim();
  const kicker = stateAbbr
    ? `${town.name}, ${stateAbbr}`
    : town.name !== displayTitle
      ? town.name
      : null;

  const harborNames = isActive
    ? extractHarborNames(harborData?.harbors, displayTitle)
    : [];
  const rawSeason = harborData?.settings?.season?.trim() || town.season?.trim();
  const seasonLabel = formatSeason(rawSeason);
  const subtitleParts = isActive
    ? [harborNames.join(", "), seasonLabel].filter(Boolean)
    : [seasonLabel].filter(Boolean);
  const subtitle = subtitleParts.length > 0 ? subtitleParts.join(" · ") : null;

  const vhfChannel =
    harborData?.settings?.vhfChannel?.trim() ||
    town.vhfChannel?.trim() ||
    undefined;
  const explicitDescription =
    harborData?.settings?.description?.trim() ||
    town.description?.trim() ||
    undefined;
  const fieldCount = featureCount(harborData?.mooringFields);
  const harborFeatureCount = featureCount(harborData?.harbors);
  const derivedDescription =
    isActive && !explicitDescription && !loadingHarbor && harborData
      ? fieldCount > 0
        ? fieldCount === 1
          ? "Town moorings in 1 mooring field."
          : `Town moorings in ${fieldCount} mooring fields.`
        : harborFeatureCount > 0
          ? "Harbor waters mapped on PierKeeper."
          : undefined
      : undefined;
  const description = explicitDescription ?? derivedDescription;
  const websiteUrl = safeWebsiteUrl(town.website);
  const websiteHost = websiteUrl
    ? new URL(websiteUrl).hostname.replace(/^www\./, "")
    : null;

  const researchedGroups =
    !isActive && publicFacts && !publicFacts.isCustomer
      ? PUBLIC_GROUP_SPECS.map((spec) => ({
          ...spec,
          items: (publicFacts[spec.key] ?? []).filter(isRenderablePublicFact),
        })).filter((group) => group.items.length > 0)
      : [];
  const hasResearchedFacts = researchedGroups.length > 0;
  const checkedDateLabel = formatCheckedDate(publicFacts?.checkedAt);
  const renderedLinkUrls = new Set<string>();
  for (const group of researchedGroups) {
    for (const fact of group.items) {
      if (fact.valueType === "link" && typeof fact.value === "string") {
        const normalized = safeWebsiteUrl(fact.value);
        if (normalized) renderedLinkUrls.add(normalized);
      }
    }
  }
  const showBottomWebsiteLink = Boolean(
    websiteUrl && !renderedLinkUrls.has(websiteUrl),
  );

  const counts = computeMooringCounts(harborData);
  const waitlistCount = harborData?.waitlistCount ?? town.waitlistCount ?? 0;
  const formatCount = (value: number) =>
    loadingHarbor ? "—" : value.toLocaleString("en-US");
  const stats = [
    { label: "Moorings", value: formatCount(counts.total) },
    { label: "Open", value: formatCount(counts.open) },
    { label: "Waitlist", value: formatCount(waitlistCount) },
  ];

  const chartMetadataFacts: Array<{
    label: string;
    value: string;
    source: string;
    mono?: boolean;
  }> = [
    {
      label: "Municipality",
      value: formatMunicipalityFact(town),
      source: "U.S. Census Bureau",
    },
    ...(town.center
      ? [
          {
            label: "Coordinates",
            value: formatCoordinates(town.center),
            source: "Chart boundary",
            mono: true,
          },
        ]
      : []),
    {
      label: "Nautical chart",
      value: "Charted coastline and shoals",
      source: "NOAA ENC",
    },
    ...(websiteHost
      ? [
          {
            label: "Official website",
            value: websiteHost,
            source: "Town directory",
          },
        ]
      : []),
  ];

  return (
    <section
      ref={sectionRef}
      role="region"
      aria-label={displayTitle}
      data-town-sheet="true"
      className={[
        "tideline-glass-place tideline-type pointer-events-auto absolute inset-x-3 bottom-3 z-20 flex max-h-[58dvh] flex-col rounded-2xl shadow-lg md:inset-x-auto md:top-20 md:left-3 md:right-auto md:bottom-auto md:max-h-[calc(100%-9.75rem)] md:w-96",
        className,
      ]
        .filter(Boolean)
        .join(" ")}
    >
      <div className="flex shrink-0 items-start justify-between gap-3 px-5 pt-5 pb-3">
        <div className="min-w-0 flex-1">
          {kicker && (
            <p className="truncate text-[11px] font-semibold uppercase tracking-[0.06em] text-tideline-muted">
              {kicker}
            </p>
          )}
          <div className="flex items-center gap-2">
            <AuthorityLogo
              src={town.logoUrl}
              alt={`${displayTitle} logo`}
              className="h-9 max-w-16 shrink-0 rounded-lg border border-tideline-line/80 bg-tideline-paper/85 object-contain p-1"
            />
            {townColor && (
              <span
                aria-hidden="true"
                data-testid="town-color-swatch"
                className="inline-block h-2.5 w-2.5 shrink-0 rounded-full border border-tideline-abyss/15"
                style={{ backgroundColor: townColor }}
              />
            )}
            <h2 className="truncate text-base font-semibold text-tideline-abyss">
              {displayTitle}
            </h2>
          </div>
          {subtitle && (
            <p className="mt-0.5 text-xs font-medium text-tideline-slate">
              {subtitle}
            </p>
          )}
        </div>

        <button
          type="button"
          aria-label="Close town sheet"
          onClick={onClose}
          className="-mt-1 -mr-1 flex h-11 w-11 shrink-0 items-center justify-center rounded-full text-tideline-slate transition-colors hover:bg-tideline-paper/70 hover:text-tideline-abyss focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta motion-reduce:transition-none"
        >
          <svg
            aria-hidden="true"
            focusable="false"
            viewBox="0 0 20 20"
            className="h-4 w-4"
            fill="none"
            stroke="currentColor"
            strokeWidth="2"
            strokeLinecap="round"
          >
            <path d="M5 5l10 10M15 5L5 15" />
          </svg>
        </button>
      </div>

      <div className="min-h-0 flex-1 overflow-y-auto px-5 pb-5">
        {town.townSheetDisabled ? (
          <p className="rounded-lg border border-slate-200 bg-slate-50 px-3 py-2 text-xs text-slate-600">
            TownSheet is not enabled for this town.
          </p>
        ) : isActive ? (
          <>
            <div className="flex flex-wrap items-center gap-2">
              <StateGlyph state="held" size="sm" label="Runs on PierKeeper" />
            </div>

            {description && (
              <p className="mt-2.5 text-[13.5px] leading-[1.45] text-tideline-slate">
                {description}
              </p>
            )}

            <dl
              aria-busy={loadingHarbor || undefined}
              className="mt-4 grid grid-cols-3 gap-2"
            >
              {stats.map((stat) => (
                <div
                  key={stat.label}
                  className="rounded-xl border border-tideline-line/80 bg-tideline-paper/65 px-3 py-2.5"
                >
                  <dt className="text-xs font-medium text-tideline-slate">
                    {stat.label}
                  </dt>
                  <dd className="tideline-tabular mt-0.5 text-lg font-semibold leading-tight text-tideline-abyss">
                    {stat.value}
                  </dd>
                </div>
              ))}
            </dl>
            {loadingHarbor && (
              <p role="status" className="sr-only">
                Loading harbor counts.
              </p>
            )}

            <div className="mt-4 flex flex-col gap-2">
              {town.permitsDisabled ? (
                <p className="rounded-lg border border-slate-200 bg-slate-50 px-3 py-2 text-xs text-slate-600">
                  Permits are not enabled for this town.
                </p>
              ) : (
                <ContextLink
                  href={contextHref(slug, "/apply")}
                  className={PRIMARY_CTA_CLASS}
                >
                  Request a mooring
                </ContextLink>
              )}
              {onShowMoorings ? (
                <button
                  type="button"
                  onClick={() => onShowMoorings(slug)}
                  className={SECONDARY_CTA_CLASS}
                >
                  Show the moorings
                </button>
              ) : (
                <ContextLink
                  href={contextHref(slug, "/")}
                  className={SECONDARY_CTA_CLASS}
                >
                  Show the moorings
                </ContextLink>
              )}
              {vhfChannel && (
                <p className="flex items-center justify-center gap-1.5 rounded-xl border border-tideline-line/80 bg-tideline-paper/65 px-3 py-2 text-xs font-medium text-tideline-slate md:hidden">
                  <span>Harbormaster on</span>
                  <span className="tideline-mono font-semibold text-tideline-abyss">
                    {formatVhfChannel(vhfChannel)}
                  </span>
                </p>
              )}
              {canManage && (
                <ContextLink
                  href={contextHref(slug, "/console/permits?tab=queue")}
                  className={SECONDARY_CTA_CLASS}
                >
                  Manage {displayTitle}
                </ContextLink>
              )}
            </div>
          </>
        ) : (
          <>
            <div>
              <StateGlyph
                state="open"
                size="sm"
                label={town.hidden ? "Hidden from Pierkeeper" : "Listed harbor"}
              />
            </div>

            {description && (
              <p className="mt-2.5 text-[13.5px] leading-[1.45] text-tideline-slate">
                {description}
              </p>
            )}

            {loadingFacts ? (
              <div
                role="status"
                aria-busy="true"
                className="mt-3 rounded-xl border border-tideline-line/80 bg-tideline-paper/65 px-3 py-2.5 text-xs text-tideline-slate"
              >
                Loading harbor details…
              </div>
            ) : factsError ? (
              <div
                role="alert"
                className="mt-3 rounded-xl border border-red-200 bg-red-50/90 px-3 py-2.5 text-xs text-red-800"
              >
                <p>{factsError}</p>
                {onRetryFacts && (
                  <button
                    type="button"
                    onClick={onRetryFacts}
                    className="mt-2 inline-flex min-h-9 items-center justify-center rounded-lg border border-red-300 bg-white px-3 py-1.5 text-xs font-semibold text-red-800 hover:bg-red-50 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta"
                  >
                    Try again
                  </button>
                )}
              </div>
            ) : hasResearchedFacts ? (
              <>
                {town.hidden && (
                  <p className="mt-3 text-[13.5px] leading-[1.45] text-tideline-slate">
                    This town is hidden from the public map.
                  </p>
                )}
                <p className="mt-3 text-xs text-tideline-slate">
                  {checkedDateLabel ? (
                    <>
                      From the town&apos;s website, checked{" "}
                      <span className="tideline-tabular">{checkedDateLabel}</span>
                    </>
                  ) : (
                    "From the town's website"
                  )}
                </p>
                <div className="mt-3 space-y-3.5">
                  {researchedGroups.map((group) => (
                    <section key={group.key} aria-label={group.label}>
                      <h3 className="mb-1.5 text-[11px] font-semibold uppercase tracking-[0.06em] text-tideline-muted">
                        {group.label}
                      </h3>
                      <ul className="divide-y divide-tideline-line/70 rounded-xl border border-tideline-line/80 bg-tideline-paper/75">
                        {group.items.map((fact) => (
                          <PublicFactRow key={fact.id} fact={fact} />
                        ))}
                      </ul>
                    </section>
                  ))}
                </div>
              </>
            ) : (
              <p className="mt-3 text-[13.5px] leading-[1.45] text-tideline-slate">
                {town.hidden
                  ? "This town is hidden from the public map."
                  : "This harbor is listed on the chart and does not run on PierKeeper yet."}
              </p>
            )}

            <dl
              aria-label="Public facts"
              className="mt-3 divide-y divide-tideline-line/60 rounded-xl border border-tideline-line/80 bg-tideline-paper/65 px-3"
            >
              {chartMetadataFacts.map((fact) => (
                <div key={fact.label} className="py-2">
                  <div className="flex items-baseline justify-between gap-2">
                    <dt className="text-[11px] font-medium text-tideline-muted">
                      {fact.label}
                    </dt>
                    <span className="text-[11px] text-tideline-muted">
                      {fact.source}
                    </span>
                  </div>
                  <dd
                    className={[
                      "mt-0.5 text-xs font-medium text-tideline-abyss",
                      fact.mono ? "tideline-mono" : "",
                    ]
                      .filter(Boolean)
                      .join(" ")}
                  >
                    {fact.value}
                  </dd>
                </div>
              ))}
            </dl>

            {showBottomWebsiteLink && websiteUrl && (
              <a
                href={websiteUrl}
                target="_blank"
                rel="noopener noreferrer"
                className={`mt-4 ${SECONDARY_CTA_CLASS}`}
              >
                Visit town website
              </a>
            )}

            {superAdmin && (
              <div className="mt-4 flex flex-col gap-2 border-t border-tideline-line/80 pt-4">
                {onSetWebsite && town.geoid && (
                  <TownWebsiteEditor
                    key={town.geoid}
                    town={town}
                    onSetWebsite={onSetWebsite}
                  />
                )}
                <button
                  type="button"
                  disabled={curationBusy}
                  onClick={() => onAddToPierKeeper?.(town)}
                  className={`${PRIMARY_CTA_CLASS} disabled:opacity-50`}
                >
                  Add this to Pierkeeper
                </button>
                <button
                  type="button"
                  disabled={curationBusy || !town.geoid}
                  onClick={() => onSetHidden?.(town, !town.hidden)}
                  className={`${SECONDARY_CTA_CLASS} disabled:opacity-50`}
                >
                  {town.hidden ? "Show in Pierkeeper" : "Hide from Pierkeeper"}
                </button>
              </div>
            )}
          </>
        )}
      </div>
    </section>
  );
}
