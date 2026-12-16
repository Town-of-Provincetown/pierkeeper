import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Link, useLocation, useParams, useSearchParams } from "react-router";
import type { components } from "@harbor/core";
import { usePageTitle } from "../usePageTitle";
import { api } from "../auth/csrf";
import { useBrand } from "../auth/ui";
import { depthUnitOf, formatDepth } from "../lib/depthUnits";
import { formatMoment } from "../lib/format";
import { resolveReturnTo } from "../lib/indexUrlState";
import type { Bbox } from "../lib/geoBounds";
import { HarborMap } from "../map/HarborMap";
import { useMapData, type MapData } from "../map/useMapData";
import { useTenant } from "../tenant/TenantThemeProvider";
import { SubjectPills, activityItemSubjects } from "../activity/SubjectPills";
import type { ActivityItem } from "../activity/feedState";
import { DetailsCard, DetailsLayout } from "../tideline/DetailsLayout";
import { FactsBox, type FactsBoxFact, type FactsBoxStatusItem } from "../tideline/FactsBox";
import {
  StateBannerGroup,
  useDetailsCapabilities,
  type StateBannerItem,
} from "../tideline/StateBanner";

type AreaDetail = components["schemas"]["AreaDetail"];
type AreaDetailActivityItem = components["schemas"]["AreaDetailActivityItem"];
type AreaDirectoryKind = components["schemas"]["AreaDirectoryKind"];

type PageState = "loading" | "ready" | "forbidden" | "missing" | "error";
type MooringFilter = "all" | "assigned" | "available" | "applied_for" | "expired" | "other";
type LogFilter = "all" | "setup" | "permits" | "applications";

const INLINE_LINK_CLASS =
  "font-medium text-tideline-abyss underline decoration-tideline-line underline-offset-3 transition-colors hover:text-tideline-magenta-hover hover:decoration-tideline-magenta-hover focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta rounded-xs motion-reduce:transition-none";

const HEADER_ACTION_CLASS =
  "inline-flex min-h-11 items-center justify-center rounded-lg border border-tideline-line bg-tideline-paper px-3.5 py-2 text-xs font-medium text-tideline-abyss transition-colors hover:bg-tideline-fog focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta sm:min-h-9 motion-reduce:transition-none";

const FILTER_BUTTON_BASE =
  "inline-flex min-h-11 items-center rounded-lg border px-3 py-1.5 text-xs font-medium transition-colors focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta sm:min-h-9 motion-reduce:transition-none";

const PRIMARY_BUTTON_CLASS =
  "inline-flex min-h-11 items-center justify-center rounded-lg border border-transparent bg-tideline-magenta px-4 py-2 text-xs font-semibold text-white transition-colors hover:bg-tideline-magenta-hover focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta motion-reduce:transition-none";

const EMPTY_FC: GeoJSON.FeatureCollection = { type: "FeatureCollection", features: [] };

const DEFAULT_MAP_SETTINGS: MapData["settings"] = {
  defaultZoom: 14,
  defaultReservedRadiusM: 15,
  ownershipVisibility: "occupancy_only",
  mooringSwingAllowanceM: 5,
  depthSafetyMarginM: 1,
  depthUnit: "ft",
  hasDepthSurvey: false,
  hasSonarSurvey: false,
};

const VALID_CATEGORIES = new Set<ActivityItem["category"]>([
  "applications",
  "permits",
  "messages",
  "payments",
  "sales",
  "vessels",
  "people",
  "email",
  "setup",
  "system",
]);

function isValidAreaKind(value: string): value is AreaDirectoryKind {
  return value === "mooring_field" || value === "restricted_area";
}

function areaKindLabel(kind: AreaDirectoryKind): string {
  return kind === "mooring_field" ? "Mooring field" : "Restricted area";
}

function formatAreaSize(areaSqM: number): string {
  const acres = areaSqM / 4046.8564224;
  if (acres >= 0.1) return `${acres.toFixed(1)} acres`;
  return `${Math.round(areaSqM).toLocaleString()} m²`;
}

function formatDepthRange(
  minDepthM: number | null | undefined,
  maxDepthM: number | null | undefined,
  unit: "ft" | "m",
): string {
  if (minDepthM == null || maxDepthM == null) return "—";
  const minText = formatDepth(minDepthM, unit);
  const maxText = formatDepth(maxDepthM, unit);
  return minText === maxText ? minText : `${minText} – ${maxText}`;
}

function formatDateOnly(iso?: string | null): string {
  if (!iso) return "";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return "";
  return d.toLocaleDateString("en-US", { month: "short", day: "numeric", year: "numeric" });
}

function humanStatus(raw: string): string {
  return raw.replace(/_/g, " ");
}

function mooringStatusMatches(status: string, filter: MooringFilter): boolean {
  if (filter === "all") return true;
  if (filter === "assigned") return status === "assigned";
  if (filter === "available") return status === "available";
  if (filter === "applied_for") return status === "applied_for";
  if (filter === "expired") return status === "expired";
  return (
    status !== "assigned" &&
    status !== "available" &&
    status !== "applied_for" &&
    status !== "expired"
  );
}

function logCategoryMatches(category: string, filter: LogFilter): boolean {
  if (filter === "all") return true;
  if (filter === "setup") return category === "setup";
  if (filter === "permits") return category === "permits";
  if (filter === "applications") return category === "applications";
  return false;
}

function categoryBadgeLabel(category: string): string {
  switch (category) {
    case "setup":
      return "Setup";
    case "permits":
      return "Permit";
    case "applications":
      return "Application";
    case "messages":
    case "email":
      return "Message";
    default:
      return humanStatus(category || "system");
  }
}

function toActivityItem(entry: AreaDetailActivityItem): ActivityItem {
  const category = VALID_CATEGORIES.has(entry.category as ActivityItem["category"])
    ? (entry.category as ActivityItem["category"])
    : "setup";
  const prominence: ActivityItem["prominence"] =
    entry.prominence === "major" ? "major" : "minor";
  const actorKind: ActivityItem["actorKind"] =
    entry.actorKind === "resident" || entry.actorKind === "staff" ? entry.actorKind : "system";
  return {
    id: entry.id,
    occurredAt: entry.occurredAt,
    recordedAt: entry.recordedAt,
    kind: entry.kind,
    category,
    prominence,
    actorKind,
    actorUserId: entry.actorUserId ?? undefined,
    actorName: entry.actorName,
    subjectUserId: entry.subjectUserId ?? undefined,
    subjectName: entry.subjectName,
    vesselId: entry.vesselId ?? undefined,
    vesselName: entry.vesselName,
    mooringId: entry.mooringId ?? undefined,
    applicationId: entry.applicationId ?? undefined,
    permitId: entry.permitId ?? undefined,
    invoiceId: entry.invoiceId ?? undefined,
    summary: entry.summary,
    link: entry.link,
    detail: entry.detail ?? {},
  };
}

/**
 * Tideline Details adapter for a mooring field or restricted area under
 * /console/areas/:kind/:id (#223).
 */
export default function AreaPage() {
  usePageTitle("Area details");

  const { kind = "", id = "" } = useParams<{ kind: string; id: string }>();
  const [searchParams] = useSearchParams();
  const location = useLocation();
  const brand = useBrand();
  const tenant = useTenant();
  const caps = useDetailsCapabilities();
  const { data: mapData } = useMapData();
  const depthUnit = depthUnitOf(mapData?.settings.depthUnit);

  const [detail, setDetail] = useState<AreaDetail | null>(null);
  const [pageState, setPageState] = useState<PageState>("loading");
  const [mooringFilter, setMooringFilter] = useState<MooringFilter>("all");
  const [logFilter, setLogFilter] = useState<LogFilter>("all");

  const loadVersion = useRef(0);
  const returnTo = useMemo(
    () => resolveReturnTo({ searchParams, state: location.state, fallback: "/console/areas" }),
    [searchParams, location.state],
  );

  const load = useCallback(async () => {
    const version = ++loadVersion.current;
    if (!isValidAreaKind(kind) || !id.trim()) {
      setDetail(null);
      setPageState("missing");
      return;
    }

    try {
      const res = await api.GET("/admin/areas/{kind}/{id}/detail", {
        params: { path: { kind, id } },
      });
      if (version !== loadVersion.current) return;
      if (res.response.status === 403) {
        setDetail(null);
        setPageState("forbidden");
        return;
      }
      if (res.response.status === 404 || res.response.status === 400) {
        setDetail(null);
        setPageState("missing");
        return;
      }
      if (!res.response.ok || !res.data) {
        setPageState("error");
        return;
      }
      setDetail(res.data);
      setPageState("ready");
    } catch {
      if (version !== loadVersion.current) return;
      setPageState("error");
    }
  }, [kind, id]);

  useEffect(() => {
    setDetail(null);
    setPageState("loading");
    setMooringFilter("all");
    setLogFilter("all");
    void load();
  }, [load]);

  useEffect(() => {
    const brandName = tenant?.name ?? "PierKeeper";
    const site = document.querySelector<HTMLMetaElement>('meta[name="site"]')?.content;
    const prefix = site ? `[${site}] ` : "";
    if (pageState === "forbidden") {
      document.title = `${prefix}Access denied · ${brandName}`;
    } else if (pageState === "ready" && detail) {
      document.title = `${prefix}${detail.area.name.trim() || "Unnamed area"} · ${brandName}`;
    } else {
      document.title = `${prefix}Area details · ${brandName}`;
    }
  }, [pageState, detail, tenant]);

  const area = detail?.area ?? null;

  const previewMapData: MapData | null = useMemo(() => {
    if (!area || !area.hasGeometry || !area.geometry) return null;
    const base: MapData = mapData ?? {
      settings: DEFAULT_MAP_SETTINGS,
      harbors: EMPTY_FC,
      approvedWaters: null,
      restrictedAreas: EMPTY_FC,
      moorings: EMPTY_FC,
      mooringFields: EMPTY_FC,
      eelgrass: EMPTY_FC,
      mooringBlocks: EMPTY_FC,
      structures: EMPTY_FC,
      patons: EMPTY_FC,
      permitAreas: [],
      waitlistCount: 0,
    };
    const feature: GeoJSON.Feature = {
      type: "Feature",
      geometry: area.geometry as unknown as GeoJSON.Geometry,
      properties: {
        id: area.id,
        kind: area.kind,
        name: area.name,
        waitlistOpen: area.waitlistOpen ?? false,
      },
    };
    const fc: GeoJSON.FeatureCollection = {
      type: "FeatureCollection",
      features: [feature],
    };
    if (area.kind === "mooring_field") {
      return {
        ...base,
        mooringFields: fc,
        restrictedAreas: EMPTY_FC,
      };
    }
    return {
      ...base,
      mooringFields: EMPTY_FC,
      restrictedAreas: fc,
    };
  }, [area, mapData]);

  const fitBbox: Bbox | null = useMemo(() => {
    if (!area?.bbox || area.bbox.length < 4) return null;
    return [area.bbox[0], area.bbox[1], area.bbox[2], area.bbox[3]];
  }, [area]);

  if (pageState === "forbidden") {
    return (
      <main className="tideline-surface tideline-type min-h-full p-4 sm:p-6">
        <div className="mx-auto max-w-2xl">
          <section
            aria-label="Access denied"
            className="space-y-3 rounded-2xl border border-tideline-line bg-tideline-paper p-6 text-tideline-abyss"
          >
            <p className="text-xs font-semibold uppercase tracking-wide text-tideline-slate tideline-tabular">
              403 · Access denied
            </p>
            <h1 className="text-xl font-semibold tracking-tight">Access denied</h1>
            <p className="text-sm text-tideline-slate">
              You do not have permission to view this area.
            </p>
            <div>
              <Link
                to="/"
                className="inline-flex min-h-11 items-center rounded-lg border border-tideline-line bg-tideline-paper px-4 py-2 text-sm font-medium text-tideline-abyss transition-colors hover:bg-tideline-fog focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta motion-reduce:transition-none"
              >
                Open public chart
              </Link>
            </div>
          </section>
        </div>
      </main>
    );
  }

  if (pageState === "missing") {
    return (
      <DetailsLayout
        breadcrumb={{ parent: { to: returnTo, label: "Fields & areas" }, current: "Not found" }}
        factsBox={
          <FactsBox
            ariaLabel="Area overview"
            status="empty"
            title="Area not found"
            emptyMessage="This mooring field or restricted area does not exist in this municipality."
          />
        }
      />
    );
  }

  if (pageState === "error" || (pageState === "ready" && !detail)) {
    return (
      <DetailsLayout
        breadcrumb={{ parent: { to: returnTo, label: "Fields & areas" }, current: "Area details" }}
        factsBox={
          <FactsBox
            ariaLabel="Area overview"
            status="error"
            title="Area details"
            errorMessage="Area details could not be loaded."
            retryLabel="Retry"
            onRetry={() => {
              setPageState("loading");
              void load();
            }}
          />
        }
      />
    );
  }

  if (pageState === "loading" || !detail || !area) {
    return (
      <DetailsLayout
        breadcrumb={{ parent: { to: returnTo, label: "Fields & areas" }, current: "Area", loading: true }}
        factsBox={
          <FactsBox
            ariaLabel="Area overview"
            status="loading"
            title="Area details"
            loadingMessage="Loading area details…"
          />
        }
      />
    );
  }

  const areaTitle = area.name.trim() || "Unnamed area";
  const isField = area.kind === "mooring_field";
  const subtitle = [areaKindLabel(area.kind), area.harborName].filter(Boolean).join(" · ");

  const banners: StateBannerItem[] = [];
  if (area.archived) {
    const dateLabel = formatDateOnly(area.removedAt);
    banners.push({
      id: "archived-area",
      tone: "neutral",
      title: dateLabel ? `Archived on ${dateLabel}` : "Archived area",
      description:
        "Archived areas hide from public maps and mooring placement checks while keeping historical records intact.",
      glyphState: "held",
      glyphLabel: "Archived",
      role: "status",
      actions: [{ label: "Restore area", to: "/console/harbor", variant: "secondary" }],
    });
  }
  if (!area.hasGeometry) {
    banners.push({
      id: "missing-geometry",
      tone: "action",
      title: "No map geometry",
      description:
        "Drawing a boundary in Harbor settings calculates moorings and depth for this area.",
      glyphState: "asked_for",
      glyphLabel: "No map geometry",
      role: "status",
      actions: [{ label: "Edit in Harbor settings", to: "/console/harbor", variant: "primary" }],
    });
  } else if (!isField && !area.archived) {
    banners.push({
      id: "restricted-area-info",
      tone: "info",
      title: "Mooring placement blocked",
      description: "Placement checks reject new moorings placed inside this restricted area.",
      glyphState: "held",
      glyphLabel: "Restricted",
      role: "status",
    });
  }

  const statusGlyphs: FactsBoxStatusItem[] = [
    area.archived
      ? { key: "status", state: "held", label: "Archived" }
      : { key: "status", state: "open", label: "Active" },
  ];
  if (isField && area.waitlistOpen != null) {
    statusGlyphs.push({
      key: "waitlist",
      state: area.waitlistOpen ? "open" : "held",
      label: area.waitlistOpen ? "Waitlist open" : "Waitlist closed",
    });
  }
  if (!area.hasGeometry) {
    statusGlyphs.push({ key: "geometry", state: "asked_for", label: "No map geometry" });
  }

  const mooringsCountText =
    isField && area.hasGeometry && area.mooringCounts
      ? `${area.mooringCounts.total} ${area.mooringCounts.total === 1 ? "mooring" : "moorings"} (${area.mooringCounts.assigned} assigned · ${area.mooringCounts.available} available)`
      : "—";

  const waitingCountText =
    isField && area.waitingCount != null
      ? `${area.waitingCount} waiting (${area.waitlistOpen ? "Open" : "Closed"})`
      : "—";

  const depthText =
    area.minDepthM != null && area.maxDepthM != null
      ? `${formatDepthRange(area.minDepthM, area.maxDepthM, depthUnit)} MLLW`
      : "—";

  const facts: FactsBoxFact[] = [
    { key: "kind", label: "Kind", value: areaKindLabel(area.kind) },
    { key: "harbor", label: "Harbor", value: area.harborName || "—" },
    { key: "moorings", label: "Moorings", value: mooringsCountText, tabular: true },
    { key: "waiting", label: "Waiting", value: waitingCountText, tabular: true },
    { key: "depth", label: "Depth range", value: depthText, tabular: true },
    {
      key: "size",
      label: "Area size",
      value: area.hasGeometry && area.areaSqM != null ? formatAreaSize(area.areaSqM) : "—",
      tabular: true,
    },
  ];

  const mooringCounts = area.mooringCounts;
  const filteredMoorings = detail.moorings.filter((m) =>
    mooringStatusMatches(m.status, mooringFilter),
  );
  const filteredActivity = detail.activity.filter((entry) =>
    logCategoryMatches(entry.category, logFilter),
  );

  return (
    <DetailsLayout
      breadcrumb={{ parent: { to: returnTo, label: "Fields & areas" }, current: areaTitle }}
      actions={
        <Link to="/console/harbor" className={HEADER_ACTION_CLASS}>
          Edit in Harbor settings →
        </Link>
      }
      banner={banners.length > 0 ? <StateBannerGroup items={banners} capabilities={caps} /> : undefined}
      factsBox={
        <FactsBox
          ariaLabel="Area overview"
          title={areaTitle}
          subtitle={subtitle}
          statusGlyphs={statusGlyphs}
          facts={facts}
          chart={
            area.hasGeometry && previewMapData ? (
              <div className="space-y-2">
                <div className="h-[260px] w-full overflow-hidden rounded-lg border border-tideline-line sm:h-[300px]">
                  <HarborMap
                    size="thumb"
                    admin
                    data={previewMapData}
                    brand={brand}
                    fit={fitBbox}
                    label={`${areaTitle} map preview`}
                  />
                </div>
                <div className="flex items-center justify-between gap-2">
                  <Link
                    to="/"
                    className={`${INLINE_LINK_CLASS} inline-flex min-h-11 items-center text-xs sm:min-h-0`}
                  >
                    Open chart →
                  </Link>
                  <Link
                    to="/console/harbor"
                    className={`${INLINE_LINK_CLASS} inline-flex min-h-11 items-center text-xs sm:min-h-0`}
                  >
                    Edit in Harbor settings →
                  </Link>
                </div>
              </div>
            ) : (
              <div className="flex h-[220px] w-full flex-col items-center justify-center gap-2 rounded-lg border border-dashed border-tideline-line bg-tideline-fog/50 p-4 text-center">
                <p className="text-sm font-medium text-tideline-abyss">No map geometry</p>
                <p className="max-w-xs text-xs text-tideline-slate">
                  Drawing a boundary in Harbor settings calculates moorings and depth.
                </p>
                <Link
                  to="/console/harbor"
                  className={`${INLINE_LINK_CLASS} inline-flex min-h-11 items-center text-xs sm:min-h-0`}
                >
                  Edit in Harbor settings →
                </Link>
              </div>
            )
          }
        />
      }
      left={
        <>
          <DetailsCard
            title="Area details"
            action={
              <Link
                to="/console/harbor"
                className={`${INLINE_LINK_CLASS} inline-flex min-h-11 items-center text-xs sm:min-h-0`}
              >
                Edit in Harbor settings
              </Link>
            }
          >
            <dl className="divide-y divide-tideline-line text-sm">
              <div className="flex items-center justify-between gap-3 py-2 first:pt-0">
                <dt className="text-tideline-slate">Kind</dt>
                <dd className="font-medium text-tideline-abyss">{areaKindLabel(area.kind)}</dd>
              </div>
              <div className="flex items-center justify-between gap-3 py-2">
                <dt className="text-tideline-slate">Harbor</dt>
                <dd className="font-medium text-tideline-abyss">{area.harborName || "—"}</dd>
              </div>
              <div className="flex items-center justify-between gap-3 py-2">
                <dt className="text-tideline-slate">Status</dt>
                <dd className="font-medium text-tideline-abyss tideline-tabular">
                  {area.archived
                    ? area.removedAt
                      ? `Archived · ${formatDateOnly(area.removedAt)}`
                      : "Archived"
                    : "Active"}
                </dd>
              </div>
              <div className="flex items-center justify-between gap-3 py-2">
                <dt className="text-tideline-slate">Waitlist</dt>
                <dd className="font-medium text-tideline-abyss">
                  {isField ? (area.waitlistOpen ? "Open" : "Closed") : "—"}
                </dd>
              </div>
              <div className="flex items-center justify-between gap-3 py-2">
                <dt className="text-tideline-slate">Rules</dt>
                <dd className="text-tideline-muted">— · Schema pending</dd>
              </div>
              <div className="flex items-center justify-between gap-3 py-2 last:pb-0">
                <dt className="text-tideline-slate">Notices</dt>
                <dd className="text-tideline-muted">— · Schema pending</dd>
              </div>
            </dl>
            <p className="mt-3 border-t border-tideline-line pt-2.5 text-xs text-tideline-slate">
              Boundary polygons, waitlist switches, and archive actions stay in Harbor settings.
            </p>
          </DetailsCard>

          {isField && (
            <>
              <DetailsCard
                title="Field waitlist"
                action={
                  <Link
                    to="/console/waitlists"
                    className={`${INLINE_LINK_CLASS} inline-flex min-h-11 items-center text-xs sm:min-h-0`}
                  >
                    Open Waitlists →
                  </Link>
                }
                status={detail.waitlist.length === 0 ? "empty" : "ready"}
                emptyMessage="No waitlisted or offered applications for this mooring field."
              >
                <ul className="divide-y divide-tideline-line">
                  {detail.waitlist.map((entry) => (
                    <li
                      key={entry.applicationId}
                      className="space-y-1.5 py-3 first:pt-0 last:pb-0"
                    >
                      <div className="flex flex-wrap items-center justify-between gap-2">
                        <div className="flex flex-wrap items-center gap-2">
                          <Link
                            to={`/console/waitlists/${encodeURIComponent(entry.applicationId)}`}
                            className="inline-flex min-h-11 items-center rounded-md border border-tideline-line bg-tideline-fog px-2 py-0.5 text-xs font-semibold text-tideline-abyss tideline-mono tideline-tabular hover:border-tideline-abyss sm:min-h-0"
                          >
                            {`#${entry.position} of ${entry.queueSize}`}
                          </Link>
                          <Link
                            to={`/console/users/${encodeURIComponent(entry.applicantUserId)}`}
                            className={`${INLINE_LINK_CLASS} inline-flex min-h-11 items-center text-sm sm:min-h-0`}
                          >
                            {entry.applicantName || entry.applicantEmail}
                          </Link>
                        </div>
                        <span
                          className={[
                            "rounded-full border px-2 py-0.5 text-[11px] font-medium capitalize",
                            entry.status === "offered"
                              ? "border-tideline-magenta/30 bg-tideline-magenta/10 text-tideline-magenta"
                              : "border-tideline-line bg-tideline-fog text-tideline-slate",
                          ].join(" ")}
                        >
                          {entry.status}
                        </span>
                      </div>
                      <p className="text-xs text-tideline-slate tideline-tabular">
                        {entry.permitTypeName}
                        {entry.vesselName ? ` · ${entry.vesselName}` : ""}
                        {entry.vesselLengthFt != null ? ` (${entry.vesselLengthFt} ft)` : ""}
                        {entry.reference ? ` · #${entry.reference}` : ""}
                      </p>
                    </li>
                  ))}
                </ul>
              </DetailsCard>

              <DetailsCard title="Message holders">
                <div className="space-y-3">
                  <p className="text-sm text-tideline-slate">
                    Messaging every holder in a mooring field opens the bulk message composer.
                  </p>
                  <div>
                    <Link to="/console/messages/new" className={PRIMARY_BUTTON_CLASS}>
                      Message holders in this area
                    </Link>
                  </div>
                </div>
              </DetailsCard>
            </>
          )}
        </>
      }
      right={
        <>
          {isField ? (
            <DetailsCard
              title="Moorings in this field"
              action={
                area.hasGeometry && mooringCounts ? (
                  <div
                    role="group"
                    aria-label="Filter moorings in field"
                    className="flex flex-wrap gap-1.5"
                  >
                    {(
                      [
                        ["all", "All", mooringCounts.total],
                        ["assigned", "Assigned", mooringCounts.assigned],
                        ["available", "Available", mooringCounts.available],
                        ["applied_for", "Applied for", mooringCounts.appliedFor],
                        ["expired", "Expired", mooringCounts.expired],
                        ["other", "Other", mooringCounts.inactive + mooringCounts.other],
                      ] as const
                    ).map(([value, label, count]) => {
                      const active = mooringFilter === value;
                      return (
                        <button
                          key={value}
                          type="button"
                          aria-pressed={active}
                          onClick={() => setMooringFilter(value)}
                          className={`${FILTER_BUTTON_BASE} tideline-tabular ${
                            active
                              ? "border-tideline-abyss bg-tideline-abyss text-tideline-paper"
                              : "border-tideline-line bg-tideline-paper text-tideline-abyss hover:bg-tideline-fog"
                          }`}
                        >
                          {`${label} (${count})`}
                        </button>
                      );
                    })}
                  </div>
                ) : undefined
              }
              status={!area.hasGeometry || filteredMoorings.length === 0 ? "empty" : "ready"}
              emptyMessage={
                !area.hasGeometry
                  ? "Draw this field's boundary in Harbor settings to see covered moorings."
                  : mooringFilter === "all"
                    ? "No moorings inside this mooring field."
                    : `No ${humanStatus(mooringFilter)} moorings in this field.`
              }
            >
              <ul className="divide-y divide-tideline-line">
                {filteredMoorings.map((m) => {
                  const depthValue = m.measuredDepthM ?? m.surveyDepthM;
                  return (
                    <li key={m.id} className="space-y-1.5 py-3 first:pt-0 last:pb-0">
                      <div className="flex flex-wrap items-center justify-between gap-2">
                        <div className="flex flex-wrap items-center gap-2">
                          <Link
                            to={`/console/moorings/${encodeURIComponent(m.id)}`}
                            className="inline-flex min-h-11 items-center rounded-md border border-tideline-line bg-tideline-fog px-2.5 py-0.5 text-xs font-semibold text-tideline-abyss tideline-mono hover:border-tideline-abyss sm:min-h-0"
                          >
                            {m.label || "Mooring"}
                          </Link>
                          <span className="rounded-full bg-tideline-fog px-2 py-0.5 text-[11px] font-medium text-tideline-slate capitalize">
                            {humanStatus(m.status)}
                          </span>
                          {m.isOffPosition && (
                            <span className="rounded-full border border-amber-300 bg-amber-50 px-2 py-0.5 text-[11px] font-medium text-amber-900">
                              Off position
                            </span>
                          )}
                        </div>
                        <span className="text-xs text-tideline-slate tideline-tabular">
                          {depthValue != null ? `${formatDepth(depthValue, depthUnit)} depth` : "Depth —"}
                          {m.ratedCapacityFt != null ? ` · Max ${m.ratedCapacityFt} ft` : ""}
                        </span>
                      </div>

                      {m.status === "assigned" && (m.holderUserId || m.holderName || m.vesselName) && (
                        <div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-tideline-slate">
                          {m.holderUserId ? (
                            <Link
                              to={`/console/users/${encodeURIComponent(m.holderUserId)}`}
                              className={`${INLINE_LINK_CLASS} inline-flex min-h-11 items-center sm:min-h-0`}
                            >
                              {m.holderName || m.holderEmail || "Holder"}
                            </Link>
                          ) : m.holderName ? (
                            <span>{m.holderName}</span>
                          ) : null}
                          {m.permitNumber && (
                            <Link
                              to={`/console/permits/${encodeURIComponent(m.permitNumber)}`}
                              className="inline-flex min-h-11 items-center rounded border border-tideline-line bg-tideline-paper px-1.5 py-0.5 text-[11px] font-medium text-tideline-abyss tideline-mono hover:border-tideline-abyss sm:min-h-0"
                            >
                              {m.permitNumber}
                            </Link>
                          )}
                          {m.vesselName && (
                            <span className="tideline-tabular">
                              {m.vesselName}
                              {m.vesselLengthFt != null ? ` (${m.vesselLengthFt} ft)` : ""}
                            </span>
                          )}
                        </div>
                      )}
                    </li>
                  );
                })}
              </ul>
            </DetailsCard>
          ) : (
            <DetailsCard title="Placement restriction">
              <div className="space-y-2 text-sm text-tideline-slate">
                <p>
                  Moorings: <span className="font-medium text-tideline-abyss">—</span>
                </p>
                <p>
                  Restricted areas block mooring placement checks inside the boundary polygon and do
                  not hold moorings or waitlists.
                </p>
              </div>
            </DetailsCard>
          )}

          <DetailsCard
            title="Logbook"
            action={
              <div role="group" aria-label="Filter logbook entries" className="flex flex-wrap gap-1.5">
                {(
                  [
                    ["all", "All"],
                    ["setup", "Setup"],
                    ["permits", "Permits"],
                    ["applications", "Waitlist"],
                  ] as const
                ).map(([value, label]) => {
                  const active = logFilter === value;
                  return (
                    <button
                      key={value}
                      type="button"
                      aria-pressed={active}
                      onClick={() => setLogFilter(value)}
                      className={`${FILTER_BUTTON_BASE} ${
                        active
                          ? "border-tideline-abyss bg-tideline-abyss text-tideline-paper"
                          : "border-tideline-line bg-tideline-paper text-tideline-abyss hover:bg-tideline-fog"
                      }`}
                    >
                      {label}
                    </button>
                  );
                })}
              </div>
            }
            status={filteredActivity.length === 0 ? "empty" : "ready"}
            emptyMessage={
              logFilter === "all"
                ? "No recorded activity for this area yet."
                : `No ${logFilter} entries recorded yet.`
            }
          >
            <ul className="divide-y divide-tideline-line">
              {filteredActivity.map((entry) => {
                const subjects = activityItemSubjects(toActivityItem(entry));
                return (
                  <li key={entry.id} className="space-y-2 py-3 first:pt-0 last:pb-0">
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <div className="flex flex-wrap items-center gap-2">
                        <span className="rounded-full bg-tideline-fog px-2 py-0.5 text-[11px] font-medium text-tideline-slate">
                          {categoryBadgeLabel(entry.category)}
                        </span>
                        <span className="text-sm font-medium text-tideline-abyss">
                          {entry.summary}
                        </span>
                      </div>
                      <span className="text-xs text-tideline-muted tideline-tabular">
                        {formatMoment(entry.recordedAt)}
                      </span>
                    </div>
                    <p className="text-xs text-tideline-slate">
                      {entry.actorName || "System"}
                      {" · "}
                      <span className="tideline-mono">{entry.kind}</span>
                    </p>
                    <SubjectPills
                      subjects={subjects}
                      mode="admin"
                      scope={{ kind: "area", id: area.id }}
                    />
                  </li>
                );
              })}
            </ul>
          </DetailsCard>
        </>
      }
    />
  );
}
