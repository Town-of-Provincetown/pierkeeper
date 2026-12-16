import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Link, useLocation, useParams, useSearchParams } from "react-router";
import type { components } from "@harbor/core";
import { usePageTitle } from "../usePageTitle";
import { api } from "../auth/csrf";
import { useBrand } from "../auth/ui";
import { useFlash } from "../flash/FlashProvider";
import { serverField, serverMessage } from "../lib/apiCall";
import { formatMoment, formatPeriod } from "../lib/format";
import { resolveReturnTo } from "../lib/indexUrlState";
import { formatPhone } from "../lib/phone";
import { useMapData } from "../map/useMapData";
import { MessageComposer } from "../messages/MessageComposer";
import { LocationMap } from "../record/RecordCost";
import { DetailsCard, DetailsLayout } from "../tideline/DetailsLayout";
import {
  FactsBox,
  type FactsBoxContact,
  type FactsBoxFact,
  type FactsBoxStatusItem,
} from "../tideline/FactsBox";
import {
  FieldsBox,
  type FieldsBoxField,
  type FieldsBoxSaveResult,
} from "../tideline/FieldsBox";
import {
  StateBannerGroup,
  useDetailsCapabilities,
  type StateBannerItem,
} from "../tideline/StateBanner";
import { adminPhotoImageUrl, InventoryPhotoStrip } from "./InventoryPhotoStrip";
import { traitsForSave } from "./admin";

type InventoryPlaceDetail = components["schemas"]["InventoryPlaceDetail"];
type InventoryPlacePermit = components["schemas"]["InventoryPlacePermit"];
type InventoryPlaceApplication = components["schemas"]["InventoryPlaceApplication"];

type PageState = "loading" | "ready" | "forbidden" | "missing" | "error";
type LogFilter = "all" | "permits" | "setup" | "messages";

const INLINE_LINK_CLASS =
  "font-medium text-tideline-abyss underline decoration-tideline-line underline-offset-3 transition-colors hover:text-tideline-magenta-hover hover:decoration-tideline-magenta-hover focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta rounded-xs motion-reduce:transition-none";

const HEADER_ACTION_CLASS =
  "inline-flex min-h-11 items-center justify-center rounded-lg border border-tideline-line bg-tideline-paper px-3.5 py-2 text-xs font-medium text-tideline-abyss transition-colors hover:bg-tideline-fog focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta sm:min-h-9 motion-reduce:transition-none";

const FILTER_BUTTON_BASE =
  "inline-flex min-h-11 items-center rounded-lg border px-3 py-1.5 text-xs font-medium transition-colors focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta sm:min-h-9 motion-reduce:transition-none";

function formatCoords(markerPoint?: number[] | null): string {
  if (!markerPoint || markerPoint.length < 2) return "Not placed";
  return `${markerPoint[1].toFixed(4)}, ${markerPoint[0].toFixed(4)}`;
}

function humanStatus(raw: string): string {
  return raw.replace(/_/g, " ");
}

function permitHref(permit: InventoryPlacePermit): string {
  const key = permit.permitNumber || permit.permitId;
  return `/console/permits/${encodeURIComponent(key)}`;
}

function applicationHref(app: InventoryPlaceApplication): string {
  return `/console/permits/${encodeURIComponent(app.applicationId)}`;
}

function logCategoryMatches(category: string, filter: LogFilter): boolean {
  if (filter === "all") return true;
  if (filter === "permits") return category === "permits" || category === "applications";
  if (filter === "setup") return category === "setup";
  if (filter === "messages") return category === "messages" || category === "email";
  return false;
}

function categoryBadgeLabel(category: string): string {
  switch (category) {
    case "permits":
      return "Permit";
    case "applications":
      return "Application";
    case "setup":
      return "Setup";
    case "messages":
    case "email":
      return "Message";
    default:
      return humanStatus(category || "system");
  }
}

/**
 * Tideline Details adapter for an inventory unit (spot or shared location) under
 * /console/inventory-records/:rootId/:unitId (#221).
 */
export default function PlacePage() {
  const { rootId = "", unitId = "" } = useParams<{ rootId: string; unitId: string }>();
  const [searchParams] = useSearchParams();
  const location = useLocation();
  const brand = useBrand();
  const flash = useFlash();
  const caps = useDetailsCapabilities();
  const { data: mapData } = useMapData();

  const [detail, setDetail] = useState<InventoryPlaceDetail | null>(null);
  const [pageState, setPageState] = useState<PageState>("loading");
  const [logFilter, setLogFilter] = useState<LogFilter>("all");

  const [msgBody, setMsgBody] = useState("");
  const [asksReply, setAsksReply] = useState(false);
  const [sendingMsg, setSendingMsg] = useState(false);
  const [msgError, setMsgError] = useState<string | null>(null);

  const loadVersion = useRef(0);
  const hasLoaded = useRef(false);

  const pageTitle = detail
    ? `${detail.node.title} — ${detail.root.name}`
    : pageState === "forbidden"
      ? "Access denied"
      : pageState === "missing"
        ? "Spot not found"
        : "Spot details";
  usePageTitle(pageTitle);

  const returnTo = useMemo(
    () =>
      resolveReturnTo({
        searchParams,
        state: location.state,
        fallback: `/console/inventory-records/${encodeURIComponent(rootId || detail?.root.id || "")}`,
      }),
    [searchParams, location.state, rootId, detail?.root.id],
  );

  const load = useCallback(async () => {
    const version = ++loadVersion.current;
    if (!unitId) {
      setDetail(null);
      setPageState("missing");
      return;
    }
    try {
      const res = await api.GET("/admin/inventory/nodes/{id}/detail", {
        params: { path: { id: unitId } },
      });
      if (version !== loadVersion.current) return;
      if (res.response.status === 403) {
        setDetail(null);
        setPageState("forbidden");
        return;
      }
      if (res.response.status === 404) {
        setDetail(null);
        setPageState("missing");
        return;
      }
      if (!res.response.ok || !res.data) {
        if (hasLoaded.current) {
          flash.error("Location details could not be refreshed.");
        } else {
          setPageState("error");
        }
        return;
      }
      hasLoaded.current = true;
      setDetail(res.data);
      setPageState("ready");
    } catch {
      if (version !== loadVersion.current) return;
      if (hasLoaded.current) {
        flash.error("Location details could not be refreshed.");
      } else {
        setPageState("error");
      }
    }
  }, [unitId, flash]);

  useEffect(() => {
    hasLoaded.current = false;
    setDetail(null);
    setPageState("loading");
    setMsgBody("");
    setMsgError(null);
    setAsksReply(false);
    setLogFilter("all");
    void load();
  }, [load]);

  const handleSaveTraits = useCallback(
    async (nextValues: Record<string, unknown>): Promise<FieldsBoxSaveResult> => {
      if (!detail) return { ok: false, error: "Location details are not loaded." };
      const traits = traitsForSave(detail.traitDefs, nextValues, detail.node.traits ?? {});
      const res = await api.PATCH("/admin/inventory/nodes/{id}", {
        params: { path: { id: detail.node.id } },
        body: { traits },
      });
      if (!res.response.ok) {
        const field = serverField(res.error);
        const message = serverMessage(res.error) ?? "Could not save details.";
        return {
          ok: false,
          error: message,
          fieldErrors: field ? { [field]: message } : undefined,
        };
      }
      setDetail((prev) =>
        prev
          ? {
              ...prev,
              node: {
                ...prev.node,
                traits,
              },
            }
          : prev,
      );
      return { ok: true };
    },
    [detail],
  );

  const singleHolder = useMemo(
    () => (detail && detail.activePermits.length === 1 ? detail.activePermits[0] : null),
    [detail],
  );

  const handleSendMessage = useCallback(async () => {
    if (!singleHolder || !detail) return;
    const trimmed = msgBody.trim();
    if (!trimmed) {
      setMsgError("Write a message first.");
      return;
    }
    setSendingMsg(true);
    setMsgError(null);
    try {
      const res = await api.POST("/admin/users/{id}/thread/messages", {
        params: { path: { id: singleHolder.holderUserId } },
        body: { body: trimmed, asksReply },
      });
      if (!res.response.ok) {
        setMsgError(serverMessage(res.error) ?? "Could not send message.");
        return;
      }
      flash.success("Message sent.");
      setMsgBody("");
      setAsksReply(false);
      void load();
    } catch {
      setMsgError("Could not send message.");
    } finally {
      setSendingMsg(false);
    }
  }, [singleHolder, detail, msgBody, asksReply, flash, load]);

  if (pageState === "forbidden") {
    return (
      <main className="tideline-surface tideline-type min-h-full p-4 sm:p-6">
        <div className="mx-auto max-w-2xl">
          <section
            aria-label="Access denied"
            className="space-y-3 rounded-2xl border border-tideline-line bg-tideline-paper p-6 text-tideline-abyss"
          >
            <h1 className="text-xl font-semibold tracking-tight">Access denied</h1>
            <p className="text-sm text-tideline-slate">
              You do not have permission to view this location.
            </p>
            <div>
              <Link
                to="/available"
                className="inline-flex min-h-11 items-center rounded-lg border border-tideline-line bg-tideline-paper px-4 py-2 text-sm font-medium text-tideline-abyss transition-colors hover:bg-tideline-fog focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta motion-reduce:transition-none"
              >
                View public availability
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
        breadcrumb={{ parent: { to: returnTo, label: "Locations" }, current: "Spot not found" }}
        factsBox={
          <FactsBox
            ariaLabel="Spot overview"
            status="empty"
            title="Spot not found"
            emptyMessage="This location or spot is missing or removed."
          />
        }
      />
    );
  }

  if (pageState === "error" || (pageState === "ready" && !detail)) {
    return (
      <DetailsLayout
        breadcrumb={{ parent: { to: returnTo, label: "Locations" }, current: "Spot details" }}
        factsBox={
          <FactsBox
            ariaLabel="Spot overview"
            status="error"
            title="Spot details"
            errorMessage="Location details could not be loaded."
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

  if (pageState === "loading" || !detail) {
    return (
      <DetailsLayout
        breadcrumb={{ parent: { to: returnTo, label: "Locations" }, current: "Spot", loading: true }}
        factsBox={
          <FactsBox
            ariaLabel="Spot overview"
            status="loading"
            title="Spot details"
            loadingMessage="Loading spot details…"
          />
        }
      />
    );
  }

  const { node, root, traitDefs, permitTypes, activePermits, pastPermits, pendingApplications, vessels, activity } =
    detail;
  const isShared = node.unlimited || node.capacity > 1;
  const unitNoun = isShared ? "location" : "spot";
  const manageHref = `/console/inventory/${encodeURIComponent(root.slug || root.id)}?node=${encodeURIComponent(node.id)}`;
  const backLabel = root.name || "Locations";

  // Build state banners above FactsBox.
  const banners: StateBannerItem[] = [];
  if (!node.effectiveActive) {
    const retiredTitle = node.retiredByAncestor
      ? "Retired with a group above it"
      : isShared
        ? "Location is retired"
        : "Spot is retired";
    const retiredDescription =
      node.retiredByAncestor && node.retiredAncestorName
        ? `Staff retired ${node.retiredAncestorName} in Locations. Active permits stay valid, and new permits stay blocked until staff restore that group.`
        : "Active permits stay valid, and new permits stay blocked until staff restore this unit in Locations.";
    banners.push({
      id: "retired-place",
      tone: "neutral",
      title: retiredTitle,
      description: retiredDescription,
      glyphState: "held",
      glyphLabel: "Retired",
      role: "status",
      actions: [{ label: "Manage in Locations →", to: manageHref, variant: "secondary" }],
    });
  } else if (node.status === "open") {
    const openTitle = isShared
      ? node.unlimited
        ? "Location is open"
        : `${node.availableCount} of ${node.capacity} open`
      : "Spot is open";
    banners.push({
      id: "open-place",
      tone: "action",
      title: openTitle,
      description: "Ready for a new permit.",
      glyphState: "open",
      glyphLabel: "Open",
      actions: [
        {
          label: "Issue a permit",
          to: "/console/issue",
          variant: "primary",
          requiredCapability: "canIssuePermits",
        },
      ],
    });
  }
  if (node.gpsMissing) {
    banners.push({
      id: "gps-missing",
      tone: "alert",
      title: "GPS missing",
      description: "Place a map point on this unit or share a parent location's point in Locations.",
      glyphState: "asked_for",
      glyphLabel: "GPS missing",
      role: "status",
      actions: [{ label: "Manage in Locations →", to: manageHref, variant: "secondary" }],
    });
  }

  // Primary status badge + optional GPS action-needed badge.
  const statusGlyphs: FactsBoxStatusItem[] = [];
  if (!node.effectiveActive) {
    statusGlyphs.push({ key: "status", state: "held", label: "Retired" });
  } else if (node.unlimited) {
    statusGlyphs.push({
      key: "status",
      state: "open",
      label: `No limit · ${node.heldCount} ${node.heldCount === 1 ? "permit" : "permits"}`,
    });
  } else if (isShared) {
    statusGlyphs.push({
      key: "status",
      state: node.availableCount > 0 ? "open" : "held",
      label:
        node.availableCount > 0
          ? `${node.availableCount} of ${node.capacity} open`
          : `${node.heldCount} of ${node.capacity} taken`,
    });
  } else {
    statusGlyphs.push({
      key: "status",
      state: node.status === "open" ? "open" : "held",
      label: node.status === "open" ? "Open" : "Occupied",
    });
  }
  if (node.gpsMissing) {
    statusGlyphs.push({ key: "gps", state: "asked_for", label: "GPS missing" });
  }

  // Hierarchy group path excludes root (shown in breadcrumb) and self (shown as h1).
  const parentGroups = node.ancestors
    .slice(1, -1)
    .map((a) => a.name)
    .filter(Boolean);
  const groupSummary = parentGroups.length > 0 ? parentGroups.join(" › ") : root.name;

  const coordsLabel = formatCoords(node.markerPoint);
  const mapFactText = node.gpsMissing
    ? "Not placed"
    : node.gpsSource === "inherited" && node.inheritedFromName
      ? `${coordsLabel} (from ${node.inheritedFromName})`
      : coordsLabel;

  const facts: FactsBoxFact[] = [
    ...(node.code ? [{ key: "code", label: "Code", value: node.code, mono: true }] : []),
    { key: "location", label: "Location", value: groupSummary },
    {
      key: "capacity",
      label: "Capacity",
      value: node.unlimited ? `No limit · ${node.heldCount} active` : `${node.heldCount} of ${node.capacity} taken`,
      tabular: true,
    },
    { key: "gps", label: "Map point", value: mapFactText, tabular: !node.gpsMissing },
    {
      key: "permitTypes",
      label: "Permit types",
      value: permitTypes.length > 0 ? permitTypes.map((pt) => pt.name).join(", ") : "None linked",
    },
  ];

  const contacts: FactsBoxContact[] = [];
  if (singleHolder) {
    contacts.push({
      key: "holder",
      label: "Holder",
      text: singleHolder.holderName || singleHolder.holderEmail,
      kind: "link",
      to: `/console/users/${encodeURIComponent(singleHolder.holderUserId)}`,
    });
    if (singleHolder.holderEmail) {
      contacts.push({ key: "email", label: "Email", text: singleHolder.holderEmail, kind: "email" });
    }
    if (singleHolder.holderPhone) {
      contacts.push({
        key: "phone",
        label: "Phone",
        text: formatPhone(singleHolder.holderPhone),
        kind: "phone",
        href: `tel:${singleHolder.holderPhone}`,
      });
    }
  }

  const traitFields: FieldsBoxField[] = traitDefs.map((def) => ({
    key: def.key,
    label: def.label,
    type: def.fieldType,
    options: def.fieldType === "select" ? def.options : undefined,
    tabular: def.fieldType === "number",
  }));

  let messageDisabledReason: string | null = null;
  if (!caps.canSendMessages) {
    messageDisabledReason = "You do not have permission to send messages.";
  } else if (activePermits.length === 0) {
    messageDisabledReason = "No active holder to message.";
  } else if (activePermits.length > 1) {
    messageDisabledReason = "Open one holder's profile above to send a message.";
  }

  const filteredActivity = activity.filter((entry) => logCategoryMatches(entry.category, logFilter));
  const subtitle =
    node.pathLabel || [root.name, ...node.ancestors.map((a) => a.name), node.title].filter(Boolean).join(" › ");

  return (
    <DetailsLayout
      breadcrumb={{ parent: { to: returnTo, label: backLabel }, current: node.title || "Spot" }}
      actions={
        <Link to={manageHref} className={HEADER_ACTION_CLASS}>
          Manage in Locations →
        </Link>
      }
      banner={banners.length > 0 ? <StateBannerGroup items={banners} capabilities={caps} /> : undefined}
      factsBox={
        <FactsBox
          ariaLabel={isShared ? "Location overview" : "Spot overview"}
          title={node.title}
          subtitle={subtitle}
          statusGlyphs={statusGlyphs}
          photo={
            node.photos.length > 0 ? (
              <img
                src={adminPhotoImageUrl(node.photos[0].id, "thumb")}
                alt={node.photos[0].caption || `${node.title} thumbnail`}
                className="h-24 w-24 rounded-lg border border-tideline-line object-cover"
              />
            ) : undefined
          }
          facts={facts}
          contacts={contacts.length > 0 ? contacts : undefined}
          chart={
            node.markerPoint && node.markerPoint.length >= 2 ? (
              <div className="h-44 w-full overflow-hidden rounded-lg border border-tideline-line">
                <LocationMap lng={node.markerPoint[0]} lat={node.markerPoint[1]} brand={brand} data={mapData} />
              </div>
            ) : (
              <div className="flex h-44 w-full flex-col items-center justify-center gap-2 rounded-lg border border-dashed border-tideline-line bg-tideline-fog/50 p-4 text-center">
                <p className="text-xs font-medium text-tideline-slate">No map point yet</p>
                <Link
                  to={manageHref}
                  className="inline-flex min-h-11 items-center text-xs font-medium text-tideline-abyss underline decoration-tideline-line underline-offset-3 hover:text-tideline-magenta-hover sm:min-h-0"
                >
                  Manage in Locations →
                </Link>
              </div>
            )
          }
        />
      }
      left={
        <>
          <FieldsBox
            title={isShared ? "Location details" : "Spot details"}
            fields={traitFields}
            values={node.traits ?? {}}
            canEdit={caps.isTownAdmin}
            recordKey={node.id}
            idPrefix="place-trait"
            emptyMessage="No custom traits configured for this inventory."
            onSave={handleSaveTraits}
          />

          <DetailsCard
            title="Photos"
            action={
              <Link to={manageHref} className="inline-flex min-h-11 items-center text-xs font-medium text-tideline-abyss underline decoration-tideline-line underline-offset-3 hover:text-tideline-magenta-hover sm:min-h-0">
                Manage photos
              </Link>
            }
            status={node.photos.length === 0 ? "empty" : "ready"}
            emptyMessage="No photos added yet."
          >
            <InventoryPhotoStrip photos={node.photos} placeName={node.title} compact />
          </DetailsCard>

          <DetailsCard
            title="Linked vessels"
            status={vessels.length === 0 ? "empty" : "ready"}
            emptyMessage="No vessels linked to active permits."
          >
            <ul className="divide-y divide-tideline-line">
              {vessels.map((v) => (
                <li key={v.id} className="flex flex-wrap items-center justify-between gap-2 py-2.5 first:pt-0 last:pb-0">
                  <div className="min-w-0">
                    <Link
                      to={`/console/vessels/${encodeURIComponent(v.id)}`}
                      className={`${INLINE_LINK_CLASS} inline-flex min-h-11 items-center text-sm sm:min-h-0`}
                    >
                      {v.name}
                    </Link>
                    <p className="text-xs text-tideline-slate tideline-tabular">
                      {v.typeName}
                      {v.lengthFt != null ? ` · ${v.lengthFt} ft` : ""}
                    </p>
                  </div>
                  <Link
                    to={`/console/permits/${encodeURIComponent(v.permitNumber || v.permitId)}`}
                    className="inline-flex min-h-11 items-center rounded-md border border-tideline-line bg-tideline-fog px-2 py-0.5 text-xs font-medium text-tideline-abyss tideline-mono hover:border-tideline-abyss sm:min-h-0"
                  >
                    {v.permitNumber}
                  </Link>
                </li>
              ))}
            </ul>
          </DetailsCard>
        </>
      }
      right={
        <>
          <DetailsCard
            title="Holders & permits"
            status={
              activePermits.length === 0 && pendingApplications.length === 0 && pastPermits.length === 0
                ? "empty"
                : "ready"
            }
            emptyMessage={`No permits or applications for this ${unitNoun} yet.`}
          >
            <div className="space-y-5">
              {activePermits.length > 0 && (
                <div className="space-y-2.5">
                  <h3 className="text-xs font-semibold uppercase tracking-wide text-tideline-slate">
                    Active permits
                  </h3>
                  <ul className="divide-y divide-tideline-line">
                    {activePermits.map((p) => (
                      <li key={p.permitId} className="space-y-1 py-3 first:pt-0 last:pb-0">
                        <div className="flex flex-wrap items-center justify-between gap-2">
                          <div className="flex flex-wrap items-center gap-2">
                            <Link
                              to={`/console/users/${encodeURIComponent(p.holderUserId)}`}
                              className={`${INLINE_LINK_CLASS} inline-flex min-h-11 items-center text-sm sm:min-h-0`}
                            >
                              {p.holderName || p.holderEmail}
                            </Link>
                            <Link
                              to={permitHref(p)}
                              className="inline-flex min-h-11 items-center rounded-md border border-tideline-line bg-tideline-fog px-2 py-0.5 text-xs font-medium text-tideline-abyss tideline-mono hover:border-tideline-abyss sm:min-h-0"
                            >
                              {p.permitNumber}
                            </Link>
                            {p.conditional && (
                              <span className="rounded-full bg-tideline-fog px-2 py-0.5 text-[11px] font-medium text-tideline-slate">
                                Conditional
                              </span>
                            )}
                          </div>
                          <span className="text-xs text-tideline-slate tideline-tabular">
                            {formatPeriod(p.periodStart, p.periodEnd)}
                          </span>
                        </div>
                        <p className="text-xs text-tideline-slate">
                          {p.permitTypeName}
                          {p.vesselName ? ` · ${p.vesselName}` : ""}
                          {p.holderEmail ? ` · ${p.holderEmail}` : ""}
                          {p.holderPhone ? ` · ${formatPhone(p.holderPhone)}` : ""}
                        </p>
                      </li>
                    ))}
                  </ul>
                </div>
              )}

              {pendingApplications.length > 0 && (
                <div className="space-y-2.5 border-t border-tideline-line pt-4 first:border-t-0 first:pt-0">
                  <h3 className="text-xs font-semibold uppercase tracking-wide text-tideline-slate">
                    Pending applications
                  </h3>
                  <ul className="divide-y divide-tideline-line">
                    {pendingApplications.map((a) => (
                      <li key={a.applicationId} className="space-y-1 py-2.5 first:pt-0 last:pb-0">
                        <div className="flex flex-wrap items-center justify-between gap-2">
                          <div className="flex flex-wrap items-center gap-2">
                            <Link
                              to={`/console/users/${encodeURIComponent(a.applicantUserId)}`}
                              className={`${INLINE_LINK_CLASS} inline-flex min-h-11 items-center text-sm sm:min-h-0`}
                            >
                              {a.applicantName || a.applicantEmail}
                            </Link>
                            <Link
                              to={applicationHref(a)}
                              className="inline-flex min-h-11 items-center rounded-md border border-tideline-line bg-tideline-fog px-2 py-0.5 text-xs font-medium text-tideline-abyss tideline-mono hover:border-tideline-abyss sm:min-h-0"
                            >
                              {`#${a.applicationNumber}`}
                            </Link>
                            <span className="rounded-full bg-tideline-fog px-2 py-0.5 text-[11px] font-medium text-tideline-slate capitalize">
                              {humanStatus(a.status)}
                            </span>
                          </div>
                          <span className="text-xs text-tideline-muted tideline-tabular">
                            {formatMoment(a.createdAt)}
                          </span>
                        </div>
                        <p className="text-xs text-tideline-slate">
                          {a.permitTypeName}
                          {a.vesselName ? ` · ${a.vesselName}` : ""}
                          {a.applicantEmail ? ` · ${a.applicantEmail}` : ""}
                        </p>
                      </li>
                    ))}
                  </ul>
                </div>
              )}

              {pastPermits.length > 0 && (
                <div className="space-y-2.5 border-t border-tideline-line pt-4 first:border-t-0 first:pt-0">
                  <h3 className="text-xs font-semibold uppercase tracking-wide text-tideline-slate">
                    Past permits
                  </h3>
                  <ul className="divide-y divide-tideline-line">
                    {pastPermits.map((p) => (
                      <li key={p.permitId} className="flex flex-wrap items-center justify-between gap-2 py-2.5 first:pt-0 last:pb-0">
                        <div className="flex flex-wrap items-center gap-2">
                          <Link
                            to={`/console/users/${encodeURIComponent(p.holderUserId)}`}
                            className={`${INLINE_LINK_CLASS} inline-flex min-h-11 items-center text-sm sm:min-h-0`}
                          >
                            {p.holderName || p.holderEmail}
                          </Link>
                          <Link
                            to={permitHref(p)}
                            className="inline-flex min-h-11 items-center rounded-md border border-tideline-line bg-tideline-fog px-2 py-0.5 text-xs font-medium text-tideline-abyss tideline-mono hover:border-tideline-abyss sm:min-h-0"
                          >
                            {p.permitNumber}
                          </Link>
                          <span className="rounded-full bg-tideline-fog px-2 py-0.5 text-[11px] font-medium text-tideline-slate capitalize">
                            {humanStatus(p.status)}
                          </span>
                        </div>
                        <span className="text-xs text-tideline-muted tideline-tabular">
                          {formatPeriod(p.periodStart, p.periodEnd)}
                        </span>
                      </li>
                    ))}
                  </ul>
                </div>
              )}
            </div>
          </DetailsCard>

          <DetailsCard title="Message holder">
            <MessageComposer
              tideline
              recipient={singleHolder?.holderName || singleHolder?.holderEmail || undefined}
              about={node.title}
              body={msgBody}
              onBodyChange={(next) => {
                setMsgBody(next);
                if (msgError) setMsgError(null);
              }}
              onSend={() => void handleSendMessage()}
              sending={sendingMsg}
              disabled={Boolean(messageDisabledReason)}
              disabledReason={messageDisabledReason}
              askReply={{ checked: asksReply, onChange: setAsksReply }}
              error={msgError}
            />
          </DetailsCard>

          <DetailsCard
            title="Logbook"
            action={
              <div role="group" aria-label="Filter logbook entries" className="flex flex-wrap gap-1.5">
                {(
                  [
                    ["all", "All"],
                    ["permits", "Permits"],
                    ["setup", "Setup"],
                    ["messages", "Messages"],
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
              logFilter === "all" ? "No recorded activity yet." : `No ${logFilter} entries recorded yet.`
            }
          >
            <ul className="divide-y divide-tideline-line">
              {filteredActivity.map((entry) => (
                <li key={entry.id} className="space-y-1 py-3 first:pt-0 last:pb-0">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="rounded-full bg-tideline-fog px-2 py-0.5 text-[11px] font-medium text-tideline-slate">
                        {categoryBadgeLabel(entry.category)}
                      </span>
                      <span className="text-sm font-medium text-tideline-abyss">{entry.summary}</span>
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
                </li>
              ))}
            </ul>
          </DetailsCard>
        </>
      }
    />
  );
}
