import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Link, useLocation, useParams, useSearchParams } from "react-router";
import type { components } from "@harbor/core";
import { usePageTitle } from "../usePageTitle";
import { api } from "../auth/csrf";
import { useAuth } from "../auth/AuthProvider";
import { isTownAdmin } from "../auth/permissions";
import { useBrand } from "../auth/ui";
import { useFlash } from "../flash/FlashProvider";
import { apiCall } from "../lib/apiCall";
import { money, formatPeriod } from "../lib/format";
import { parsePoint } from "../lib/geojson";
import { resolveReturnTo } from "../lib/indexUrlState";
import { waitlistRank } from "../lib/queueLane";
import { useMapData } from "../map/useMapData";
import { actionItemsChanged } from "../nav/useActionItems";
import { VesselCard } from "../people/VesselCard";
import type { WaitlistRedactedField } from "../waitlists/PublicWaitlistControls";
import {
  AdminPublicWaitlistCard,
  CustomerOfferResponseCard,
  WaitlistDeniedView,
  WaitlistOfferHistoryCard,
  buildWaitlistBanners,
  isWaitlistStatus,
} from "../waitlists/WaitlistEntryAdapter";
import { PermitVesselsPanel } from "./PermitVesselsPanel";
import type { SubjectKind, SubjectPill, SubjectScope } from "../activity/SubjectPills";
import { DetailsCard, DetailsLayout } from "../tideline/DetailsLayout";
import { FactsBox, type FactsBoxContact, type FactsBoxFact, type FactsBoxStatusItem } from "../tideline/FactsBox";
import {
  StateBannerGroup,
  resolveMunicipalityLabel,
  useDetailsCapabilities,
  type StateBannerItem,
} from "../tideline/StateBanner";
import { stateForDomainStatus, type TidelineState } from "../tideline/StateGlyph";
import { AdminReview, type HMField } from "./AdminReview";
import { ApplicantCard } from "./ApplicantCard";
import { LocationMap, RecordCost, RenewPanel, permitRenewalTiming } from "./RecordCost";
import {
  InsuranceSection,
  OutstandingRequirements,
  RecordConditions,
  RecordDetails,
  ReviewYourInfo,
  type FieldDef,
  type PermitTypeFieldDef,
} from "./RecordDetails";
import { RecordHistory } from "./RecordHistory";
import { RecordPermitPanel } from "./RecordPermitPanel";
import { LogEntryComposer } from "../incidents/LogEntryComposer";
import { Button } from "../ui/Button";
import { fmtDate } from "./format";

type PermitView = components["schemas"]["PermitView"];
type Detail = components["schemas"]["AdminApplicationDetail"];
type ProfileField = components["schemas"]["ProfileField"];
type TypeWithFields = { name?: string; fields?: (HMField & PermitTypeFieldDef & { hmAssigned?: boolean })[] };

export type RecordMode = "personal" | "admin";

const HEADER_LINK_BTN_CLASS =
  "inline-flex min-h-11 items-center justify-center rounded-lg border border-tideline-line bg-tideline-paper px-3 py-1.5 text-xs font-medium text-tideline-abyss transition-colors hover:bg-tideline-fog focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta sm:min-h-9 motion-reduce:transition-none";

const INLINE_LINK_CLASS =
  "font-medium text-tideline-abyss underline decoration-tideline-line underline-offset-3 transition-colors hover:text-tideline-magenta-hover hover:decoration-tideline-magenta-hover focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta rounded-xs motion-reduce:transition-none";

function paymentGlyph(
  paymentState: PermitView["paymentState"],
  balanceCents: number,
): FactsBoxStatusItem | null {
  if (!paymentState) return null;
  switch (paymentState) {
    case "open":
      return { key: "payment", state: "lapses_soon", label: `${money(balanceCents)} due` };
    case "paid":
      return { key: "payment", state: "held", label: "Paid" };
    case "refunded":
      return { key: "payment", state: "in_grace", label: "Refunded" };
    case "void":
      return { key: "payment", state: "open", label: "Cancelled" };
    default:
      return { key: "payment", state: "open", label: "Not billed" };
  }
}

function statusGlyphState(status: string): TidelineState {
  return (
    stateForDomainStatus(status) ??
    (status === "expired" ? "in_grace" : status === "approved" ? "asked_for" : "open")
  );
}

// PermitRecord is THE page for one permit record, at every stage from application to permit.
// One page, two contexts, and the URL decides which (convention #20):
//   personal (/permits/:key)       — the holder's own record: details, cost and payment,
//                                    renewal, their correspondence and the activity.
//   admin    (/console/permits/:key, /console/applications/:id)
//                                  — the same record with the harbormaster's data and actions:
//                                    the decision, the permit and its invoices, the applicant,
//                                    the vessel, and email delivery in the History.
export default function PermitRecord({
  mode,
  defaultBack,
}: {
  mode: RecordMode;
  defaultBack?: { to: string; label: string };
}) {
  const params = useParams();
  const [searchParams] = useSearchParams();
  const location = useLocation();
  const key = params.key ?? params.id ?? "";
  const asAdmin = mode === "admin";
  const brand = useBrand();
  const flash = useFlash();
  const { me } = useAuth();
  const capabilities = useDetailsCapabilities();
  const municipalityLabel = resolveMunicipalityLabel(capabilities);

  const [view, setView] = useState<PermitView | null>(null);
  const [detail, setDetail] = useState<Detail | null>(null);
  const [fieldDefs, setFieldDefs] = useState<Map<string, FieldDef>>(new Map());
  const [permitTypes, setPermitTypes] = useState<TypeWithFields[]>([]);
  const [hmFields, setHmFields] = useState<HMField[]>([]);
  const [profileFields, setProfileFields] = useState<ProfileField[]>([]);
  const { data: mapData } = useMapData();
  const [loadState, setLoadState] = useState<"loading" | "ready" | "forbidden" | "missing" | "error">("loading");
  const [editingProfile, setEditingProfile] = useState(false);
  const [offeringSpot, setOfferingSpot] = useState(false);
  const [showLogEntry, setShowLogEntry] = useState(false);
  const [publicOverride, setPublicOverride] = useState<{
    suppressed: boolean;
    redactedFields: WaitlistRedactedField[];
  } | null>(null);
  const loadVersion = useRef(0);
  const hasLoaded = useRef(false);

  const title =
    loadState === "forbidden"
      ? "Access denied"
      : view
        ? view.phase === "granted"
          ? view.permitNumber
            ? `Permit ${view.permitNumber}`
            : "Permit"
          : isWaitlistStatus(view.status)
            ? `Waitlist ${view.reference || detail?.reference || ""}`.trim()
            : `Application ${view.reference || detail?.reference || ""}`.trim()
        : "Permit";
  usePageTitle(title);

  const isAdminHere = isTownAdmin(me);
  const viewerIsHolder = !asAdmin && !!me && !!view?.holderEmail && me.email === view.holderEmail;

  const load = useCallback(async () => {
    const version = ++loadVersion.current;
    const failed = (status?: number) => {
      if (status === 403) {
        setLoadState("forbidden");
      } else if (status === 404) {
        setLoadState("missing");
      } else if (hasLoaded.current) {
        flash.error("Permit details could not be refreshed.");
      } else {
        setLoadState("error");
      }
    };

    try {
      const res = await api.GET("/permits/view/{key}", { params: { path: { key } } });
      if (version !== loadVersion.current) return;
      if (!res.response.ok || !res.data) {
        failed(res.response.status);
        return;
      }
      const v = res.data;
      setView(v);
      setPublicOverride(null);

      const defs = new Map<string, FieldDef>();
      const addDefs = (types: TypeWithFields[]) => {
        for (const t of types) {
          for (const f of t.fields ?? []) {
            if (f.id) defs.set(f.id, { label: f.label, type: f.type });
          }
        }
      };

      if (!asAdmin) {
        const { data: types } = await api.GET("/apply/permit-types");
        if (version !== loadVersion.current) return;
        const typeList = (types ?? []) as TypeWithFields[];
        addDefs(typeList);
        setPermitTypes(typeList);
        setFieldDefs(defs);
        setDetail(null);
        setHmFields([]);
        hasLoaded.current = true;
        setLoadState("ready");
        return;
      }

      const appId = v.applicationId;
      const [typesRes, profileRes, detailRes] = await Promise.all([
        api.GET("/admin/permit-types"),
        api.GET("/admin/profile-fields"),
        appId ? api.GET("/admin/applications/{id}", { params: { path: { id: appId } } }) : Promise.resolve(null),
      ]);
      if (version !== loadVersion.current) return;
      if (detailRes && detailRes.response.status === 403) {
        failed(403);
        return;
      }
      const types = (typesRes.data ?? []) as TypeWithFields[];
      addDefs(types);
      setPermitTypes(types);
      setFieldDefs(defs);
      setProfileFields((profileRes.data?.fields as ProfileField[]) ?? []);
      const d = detailRes?.data ?? null;
      setDetail(d);
      if (d) {
        const myType = types.find((t) => t.name === d.permitTypeName);
        setHmFields((myType?.fields ?? []).filter((f) => f.id && f.hmAssigned));
      } else {
        setHmFields([]);
      }
      hasLoaded.current = true;
      setLoadState("ready");
    } catch {
      if (version === loadVersion.current) failed();
    }
  }, [asAdmin, flash, key]);

  async function handleOfferSpot() {
    if (!view?.applicationId || offeringSpot) return;
    setOfferingSpot(true);
    try {
      await apiCall(
        () =>
          api.POST("/admin/applications/{id}/offer", {
            params: { path: { id: view.applicationId! } },
          }),
        {
          flash,
          success: "Spot offered to the applicant.",
          errors: {
            403: "Waitlists are not enabled for this Authority.",
            409: "Could not offer a spot from the current status.",
          },
          onSuccess: () => void load(),
        },
      );
    } finally {
      setOfferingSpot(false);
    }
  }

  useEffect(() => {
    hasLoaded.current = false;
    setLoadState("loading");
    setView(null);
    setDetail(null);
    setEditingProfile(false);
    setPublicOverride(null);
    void load();
    return () => {
      ++loadVersion.current;
    };
  }, [load]);

  const readAppId = view?.applicationId;
  const canMarkRead = !!readAppId && (asAdmin || viewerIsHolder);
  useEffect(() => {
    if (!canMarkRead || !readAppId) return;
    const req = asAdmin
      ? api.POST("/admin/applications/{id}/read", { params: { path: { id: readAppId } } })
      : api.POST("/applications/{id}/read", { params: { path: { id: readAppId } } });
    void req.then(() => actionItemsChanged()).catch(() => {});
  }, [canMarkRead, readAppId, asAdmin, view?.activity?.length]);

  const activeTypeFields = useMemo(() => {
    const typeName = detail?.permitTypeName ?? view?.permitTypeName;
    if (!typeName) return [] as PermitTypeFieldDef[];
    const match = permitTypes.find((t) => t.name === typeName);
    return match?.fields ?? [];
  }, [detail?.permitTypeName, permitTypes, view?.permitTypeName]);

  const fallbackBack = asAdmin
    ? (defaultBack ?? { to: "/console/permits?tab=queue", label: "Permits & applications" })
    : { to: "/applications", label: "My permits & applications" };
  const resolvedBackTo = asAdmin
    ? resolveReturnTo({ searchParams, state: location.state, fallback: fallbackBack.to })
    : fallbackBack.to;
  const back = {
    to: resolvedBackTo,
    label:
      asAdmin && resolvedBackTo.startsWith("/console/waitlists")
        ? "Waitlists"
        : fallbackBack.label,
  };

  if (loadState === "loading") {
    return (
      <DetailsLayout
        backLink={asAdmin ? undefined : back}
        breadcrumb={
          asAdmin
            ? { parent: back, current: "Record", loading: true }
            : undefined
        }
        factsBox={
          <FactsBox
            ariaLabel="Permit record overview"
            status="loading"
            title="Permit"
            loadingMessage="Loading…"
          />
        }
      />
    );
  }

  if (loadState === "forbidden") {
    return <WaitlistDeniedView />;
  }

  if (loadState === "missing") {
    return (
      <DetailsLayout
        backLink={asAdmin ? undefined : back}
        breadcrumb={
          asAdmin
            ? { parent: back, current: "Record not found" }
            : undefined
        }
        factsBox={
          <FactsBox
            ariaLabel="Permit record overview"
            status="empty"
            title="Permit not found"
            emptyMessage="We couldn't find that permit, or you don't have access to it."
          />
        }
      />
    );
  }

  if (loadState === "error" || !view) {
    return (
      <DetailsLayout
        backLink={asAdmin ? undefined : back}
        breadcrumb={
          asAdmin
            ? { parent: back, current: "Record" }
            : undefined
        }
        factsBox={
          <FactsBox
            ariaLabel="Permit record overview"
            status="error"
            title="Permit"
            errorMessage="Permit details could not be loaded."
            retryLabel="Try again"
            onRetry={() => {
              setLoadState("loading");
              void load();
            }}
          />
        }
      />
    );
  }

  // Personal view of someone else's record: offer the admin view without rendering record data.
  if (!asAdmin && isAdminHere && !viewerIsHolder) {
    const adminKey = view.permitNumber || view.applicationId || view.permitId;
    return (
      <DetailsLayout
        backLink={back}
        factsBox={
          <section
            aria-label="Permit record access"
            className="rounded-2xl border border-tideline-line bg-tideline-paper p-5 text-tideline-abyss space-y-2.5"
          >
            <h1 className="text-xl font-semibold tracking-tight text-tideline-abyss sm:text-[22px]">
              {title}
            </h1>
            {view.permitTypeName && (
              <p className="text-sm text-tideline-slate">{view.permitTypeName}</p>
            )}
            <p className="text-sm text-tideline-slate">
              This record belongs to {view.holderName || view.holderEmail}. Your personal pages show only your own permits.
            </p>
            <Link
              to={`/console/permits/${adminKey}`}
              className="inline-flex min-h-11 items-center font-medium text-tideline-magenta underline decoration-tideline-magenta/40 underline-offset-3 hover:text-tideline-magenta-hover sm:min-h-0"
            >
              Open it in the admin view →
            </Link>
          </section>
        }
      />
    );
  }

  const granted = view.phase === "granted";
  const isWaitlistPhase = !granted && isWaitlistStatus(view.status);
  const locPoint = parsePoint(view.location?.point);
  const appRef = view.reference || detail?.reference || "";
  const renewalTiming = permitRenewalTiming(view);
  const waitlistRankText =
    view.phase === "application" ? waitlistRank(view.waitlistPosition, view.waitlistSize) : null;
  const waitingSinceText = view.waitlistedAt ? fmtDate(view.waitlistedAt) : "Unknown";

  const recordScope: SubjectScope | undefined = view.permitId
    ? { kind: "permit", id: view.permitId }
    : view.applicationId
      ? { kind: "application", id: view.applicationId }
      : undefined;

  const recordOmitIds: Partial<Record<SubjectKind, string[]>> = {
    permit: [view.permitId, view.applicationId, view.permitNumber].filter((x): x is string => Boolean(x)),
    application: [view.applicationId, view.reference].filter((x): x is string => Boolean(x)),
  };

  const recordSubjects: SubjectPill[] = [];
  if (asAdmin && detail) {
    if (detail.applicant?.userId) {
      recordSubjects.push({
        kind: "person",
        id: detail.applicant.userId,
        label: detail.applicant.displayName || view.holderName || detail.applicant.email,
        link: `/console/users/${detail.applicant.userId}`,
      });
    }
    if (detail.vessel?.id) {
      recordSubjects.push({
        kind: "vessel",
        id: detail.vessel.id,
        label: detail.vessel.name || view.vesselName || undefined,
        link: `/console/vessels/${detail.vessel.id}`,
      });
    }
    const adminSubjectMooringId = detail.mooringId ?? view.offeredMooringId ?? null;
    if (adminSubjectMooringId) {
      recordSubjects.push({
        kind: "mooring",
        id: adminSubjectMooringId,
        label: view.location?.kind === "mooring" ? view.location.label : undefined,
        link: `/console/moorings/${adminSubjectMooringId}`,
      });
    }
  }
  const seenInvoices = new Set<string>();
  for (const charge of view.charges ?? []) {
    if (!charge.invoiceId || seenInvoices.has(charge.invoiceId)) continue;
    seenInvoices.add(charge.invoiceId);
    if (asAdmin) {
      recordSubjects.push({
        kind: "invoice",
        id: charge.invoiceId,
        link: `/console/invoices/${charge.invoiceId}`,
      });
    } else if (viewerIsHolder) {
      recordSubjects.push({
        kind: "invoice",
        id: charge.invoiceId,
        link: `/invoices/${charge.invoiceId}`,
      });
    }
  }

  // Banners
  const banners: StateBannerItem[] = isWaitlistPhase
    ? buildWaitlistBanners({
        asAdmin,
        viewerIsHolder,
        view,
        positionText: waitlistRankText,
        waitingSinceText,
        offering: offeringSpot,
        onOfferSpot: () => void handleOfferSpot(),
      })
    : [];
  const outstandingCount = view.outstanding?.length ?? 0;
  const openInvoiceId = (view.charges ?? []).find((c) => c.status === "owed" && c.invoiceId)?.invoiceId;
  const isPendingReview = detail && ["submitted", "under_review", "approved", "awaiting_applicant"].includes(detail.status);

  if (!granted) {
    if (asAdmin && (view.status === "awaiting_applicant" || outstandingCount > 0)) {
      const isMooringApp = Boolean(detail?.kind);
      banners.push({
        id: "awaiting-applicant",
        tone: "action",
        role: "status",
        glyphState: "asked_for",
        glyphLabel: view.status === "awaiting_applicant" ? "Awaiting applicant" : "Outstanding items",
        title:
          outstandingCount > 0
            ? `Information requested · ${outstandingCount} outstanding ${outstandingCount === 1 ? "item" : "items"}`
            : "Awaiting applicant response",
        description:
          "You can still review placement, grant conditionally, or send a follow-up in the History.",
        actions: isPendingReview
          ? [
              {
                label: isMooringApp ? "Approve & place mooring" : "Approve & issue permit",
                variant: "primary",
                requiredCapability: "canIssuePermits",
                onClick: () => document.getElementById("admin-review-section")?.scrollIntoView({ behavior: "smooth" }),
              },
            ]
          : undefined,
      });
    } else if (!asAdmin && viewerIsHolder && (view.status === "awaiting_applicant" || outstandingCount > 0)) {
      banners.push({
        id: "needs-reply",
        tone: "action",
        role: "status",
        glyphState: "asked_for",
        glyphLabel: "Needs your reply",
        title:
          outstandingCount > 0
            ? `The harbormaster asked for ${outstandingCount} ${outstandingCount === 1 ? "item" : "items"} before approval`
            : "Information requested",
        description: "Submit any missing items below or reply to the harbormaster in History.",
      });
    }
  } else {
    const balanceDue = view.paymentState === "open" && view.balanceCents > 0;
    const renewUrgent = renewalTiming.isInGrace || renewalTiming.isLapsesSoon;
    if (asAdmin && (view.conditional || balanceDue)) {
      const titleParts = [
        view.permitNumber ? `Permit #${view.permitNumber}` : "Permit",
        view.conditional ? "Conditional" : null,
        view.periodEnd ? `Expires ${fmtDate(view.periodEnd)}` : null,
      ].filter(Boolean);
      banners.push({
        id: "granted-admin-status",
        tone: "action",
        role: "status",
        glyphState: balanceDue ? "lapses_soon" : "asked_for",
        glyphLabel: balanceDue ? `${money(view.balanceCents)} due` : "Conditional",
        title: titleParts.join(" · "),
        description: view.conditional
          ? "Granted conditionally — the holder must finish their profile to finalize the permit."
          : "Balance due on this permit.",
        actions: openInvoiceId
          ? [
              {
                label: "Open invoice",
                to: `/console/invoices/${openInvoiceId}`,
                variant: "secondary",
              },
            ]
          : undefined,
      });
    } else if (!asAdmin && viewerIsHolder && (balanceDue || renewUrgent)) {
      const glyphLabel = [
        balanceDue ? `${money(view.balanceCents)} due` : null,
        renewalTiming.isInGrace ? "In grace" : renewalTiming.isLapsesSoon ? "Lapses soon" : null,
      ]
        .filter(Boolean)
        .join(" · ");
      const bannerTitle =
        balanceDue && renewUrgent
          ? `Balance due ${money(view.balanceCents)} and renewal open`
          : balanceDue
            ? `Balance due ${money(view.balanceCents)}`
            : renewalTiming.isInGrace
              ? "Permit in grace period · renewal open"
              : "Permit lapses soon · renewal open";
      banners.push({
        id: "granted-personal-action",
        tone: "action",
        role: "status",
        glyphState: renewalTiming.isInGrace ? "in_grace" : "lapses_soon",
        glyphLabel,
        title: bannerTitle,
        description: "Complete payment or renew below to keep your permit active.",
        actions: [
          ...(balanceDue
            ? [
                {
                  label: `Pay ${money(view.balanceCents)}`,
                  variant: "primary" as const,
                  onClick: () => document.getElementById("record-cost")?.scrollIntoView({ behavior: "smooth" }),
                },
              ]
            : []),
          ...(renewUrgent
            ? [
                {
                  label: "Renew permit",
                  variant: balanceDue ? ("secondary" as const) : ("primary" as const),
                  onClick: () => document.getElementById("record-renew")?.scrollIntoView({ behavior: "smooth" }),
                },
              ]
            : []),
        ],
      });
    }
  }

  // FactsBox facts
  const facts: FactsBoxFact[] = [];
  if (granted && view.permitNumber) {
    facts.push({
      key: "permitNumber",
      label: "Permit #",
      value: `#${view.permitNumber}`,
      mono: true,
    });
  } else if (!granted && appRef) {
    facts.push({
      key: "reference",
      label: "Reference",
      value: appRef,
      mono: true,
    });
  }
  facts.push({
    key: "permitType",
    label: "Permit type",
    value: view.permitTypeName,
  });
  if (view.periodStart || view.periodEnd) {
    facts.push({
      key: "period",
      label: "Period",
      value: formatPeriod(view.periodStart, view.periodEnd),
      tabular: true,
    });
  }
  const effectiveVesselName = view.vesselName || (asAdmin ? detail?.vessel?.name : undefined);
  const effectiveVesselType = view.vesselType || (asAdmin ? detail?.vessel?.typeName : undefined);
  const effectiveVesselLoa = view.vesselLoaFt ?? (asAdmin ? detail?.vessel?.lengthFt : undefined);
  const vesselSub = [effectiveVesselType, effectiveVesselLoa != null ? `${effectiveVesselLoa} ft` : undefined]
    .filter(Boolean)
    .join(" · ");
  if (effectiveVesselName || vesselSub) {
    const vesselText = [effectiveVesselName, vesselSub].filter(Boolean).join(" · ");
    facts.push({
      key: "vessel",
      label: "Vessel",
      tabular: true,
      value:
        asAdmin && detail?.vessel?.id ? (
          <>
            <Link to={`/console/vessels/${detail.vessel.id}`} className={INLINE_LINK_CLASS}>
              {effectiveVesselName || detail.vessel.name}
            </Link>
            {vesselSub ? <span className="text-tideline-slate">{` · ${vesselSub}`}</span> : null}
          </>
        ) : (
          vesselText
        ),
    });
  }
  if (isWaitlistPhase) {
    facts.push({
      key: "waitingSince",
      label: "Waiting since",
      value: waitingSinceText,
      tabular: true,
    });
  }
  if (view.location && view.location.kind !== "none" && view.location.label) {
    const adminMooringId = asAdmin ? (view.offeredMooringId ?? detail?.mooringId ?? null) : null;
    const locLabel = granted
      ? view.location.kind === "mooring"
        ? "Mooring"
        : "Spot"
      : isWaitlistPhase && view.status === "offered" && view.location.kind === "mooring"
        ? "Offered mooring"
        : view.location.kind === "mooring"
          ? "Requested mooring"
          : "Requested spot";
    facts.push({
      key: "location",
      label: locLabel,
      mono: true,
      value:
        adminMooringId && view.location.kind === "mooring" ? (
          <Link to={`/console/moorings/${adminMooringId}`} className={INLINE_LINK_CLASS}>
            {view.location.label}
          </Link>
        ) : (
          view.location.label
        ),
    });
  }
  if (view.appliedAt) {
    facts.push({
      key: "applied",
      label: "Applied",
      value: fmtDate(view.appliedAt),
      tabular: true,
    });
  }

  const contacts: FactsBoxContact[] | undefined = asAdmin
    ? [
        ...(detail?.applicant || view.holderName || view.holderEmail
          ? [
              {
                key: "holder",
                label: "Holder",
                text: detail?.applicant?.displayName || view.holderName || view.holderEmail || "Unknown",
                kind: detail?.applicant?.userId ? ("link" as const) : ("text" as const),
                to: detail?.applicant?.userId ? `/console/users/${detail.applicant.userId}` : undefined,
              },
            ]
          : []),
        ...(detail?.applicant?.email || view.holderEmail
          ? [
              {
                key: "email",
                text: detail?.applicant?.email || view.holderEmail || "",
                kind: "email" as const,
              },
            ]
          : []),
        ...(detail?.applicant?.phone
          ? [
              {
                key: "phone",
                text: detail.applicant.phone,
                kind: "phone" as const,
              },
            ]
          : []),
      ]
    : undefined;

  const statusGlyphs: FactsBoxStatusItem[] = [
    {
      key: "status",
      state: statusGlyphState(view.status),
      label: view.status.replace(/_/g, " "),
    },
  ];
  if (isWaitlistPhase && (view.rejectedOffers ?? 0) > 0) {
    statusGlyphs.push({ key: "keptPlace", state: "in_grace", label: "Kept place" });
  }
  if (view.conditional) {
    statusGlyphs.push({ key: "conditional", state: "asked_for", label: "Conditional" });
  }
  if (renewalTiming.isInGrace) {
    statusGlyphs.push({ key: "renewal", state: "in_grace", label: "In grace" });
  } else if (renewalTiming.isLapsesSoon) {
    statusGlyphs.push({ key: "renewal", state: "lapses_soon", label: "Lapses soon" });
  }
  const payGlyph = paymentGlyph(view.paymentState, view.balanceCents);
  if (payGlyph) {
    statusGlyphs.push(payGlyph);
  }

  const factsTitle = granted
    ? view.permitNumber
      ? `Permit #${view.permitNumber}`
      : "Permit # pending"
    : isWaitlistPhase
      ? appRef
        ? `Waitlist entry ${appRef}`
        : "Waitlist entry"
      : `Application ${appRef}`.trim();

  const factsSubtitle = `${municipalityLabel} · ${
    granted
      ? "Granted permit"
      : isWaitlistPhase
        ? waitlistRankText
          ? `Queue ${waitlistRankText}`
          : "Waitlist entry"
        : detail?.createdAt
          ? `Submitted ${fmtDate(detail.createdAt)}`
          : "Application in review"
  }`;

  const adminHeaderMooringId = asAdmin ? (detail?.mooringId ?? view.offeredMooringId ?? null) : null;
  const pageActions = asAdmin ? (
    <>
      {detail?.applicant?.userId && (
        <Link to={`/console/users/${detail.applicant.userId}`} className={HEADER_LINK_BTN_CLASS}>
          Open holder
        </Link>
      )}
      {adminHeaderMooringId && (
        <Link to={`/console/moorings/${adminHeaderMooringId}`} className={HEADER_LINK_BTN_CLASS}>
          Open mooring
        </Link>
      )}
    </>
  ) : isAdminHere && viewerIsHolder && view.applicationId ? (
    <Link
      to={`/console/permits/${view.permitNumber || view.applicationId}`}
      className={HEADER_LINK_BTN_CLASS}
    >
      Open the admin view of this record →
    </Link>
  ) : undefined;

  return (
    <DetailsLayout
      backLink={asAdmin ? undefined : back}
      breadcrumb={
        asAdmin
          ? {
              parent: back,
              current:
                view.permitNumber ||
                appRef ||
                (granted ? "Permit" : "Application"),
            }
          : undefined
      }
      actions={pageActions}
      banner={
        <StateBannerGroup
          items={banners}
          includeSupportBanner={asAdmin}
          checkedFeatures={["messaging", "permits"]}
          capabilities={capabilities}
        />
      }
      factsBox={
        <FactsBox
          ariaLabel="Permit record overview"
          title={factsTitle}
          subtitle={factsSubtitle}
          facts={facts}
          contacts={contacts}
          contactSlot={
            !asAdmin ? (
              <div className="text-sm text-tideline-slate">
                Issued by <span className="font-medium text-tideline-abyss">{municipalityLabel}</span>
                {(view.holderName || view.holderEmail) && (
                  <>
                    {" · "}Holder:{" "}
                    <span className="font-medium text-tideline-abyss">
                      {view.holderName || view.holderEmail}
                    </span>
                    {view.holderName && view.holderEmail && (
                      <span className="text-tideline-muted break-all">{` (${view.holderEmail})`}</span>
                    )}
                  </>
                )}
              </div>
            ) : undefined
          }
          statusGlyphs={statusGlyphs}
          chart={
            locPoint && capabilities.canViewChart ? (
              <figure className="space-y-1.5">
                <div className="overflow-hidden rounded-xl border border-tideline-line">
                  <LocationMap lng={locPoint.lng} lat={locPoint.lat} brand={brand} data={mapData} />
                </div>
                <figcaption className="flex flex-wrap items-center justify-between gap-2 text-xs text-tideline-muted">
                  <span className="tideline-mono font-medium text-tideline-abyss">
                    {view.location?.label || "Permitted location"}
                  </span>
                  <Link
                    to={`/?lng=${locPoint.lng}&lat=${locPoint.lat}`}
                    className={INLINE_LINK_CLASS}
                  >
                    Open chart →
                  </Link>
                </figcaption>
              </figure>
            ) : undefined
          }
        />
      }
      left={
        <>
          <RecordDetails
            view={view}
            detail={detail}
            fieldDefs={fieldDefs}
            permitTypeFields={activeTypeFields}
            asAdmin={asAdmin}
          />
          {isWaitlistPhase && asAdmin && detail && view.applicationId && (
            <AdminPublicWaitlistCard
              applicationId={view.applicationId}
              label={detail.applicant.displayName || detail.applicant.email || view.reference || "Applicant"}
              suppressed={publicOverride?.suppressed ?? detail.publicWaitlistSuppressed ?? true}
              redactedFields={
                (publicOverride?.redactedFields ??
                  detail.publicWaitlistRedactedFields ??
                  []) as WaitlistRedactedField[]
              }
              brand={brand}
              onEntryChange={(_id, next) => setPublicOverride(next)}
            />
          )}
          <RecordConditions view={view} />
          <PermitVesselsPanel view={view} asAdmin={asAdmin} viewerIsHolder={viewerIsHolder} brand={brand} onChanged={load} />
          {asAdmin && detail ? (
            <>
              <ApplicantCard
                applicant={detail.applicant}
                profileFields={profileFields}
                editing={editingProfile}
                onEdit={() => setEditingProfile(true)}
                onCancel={() => setEditingProfile(false)}
                onSaved={() => void load()}
                brand={brand}
              />
              {detail.vessel ? (
                <VesselCard v={detail.vessel} insurance={detail.vessel.insurance ?? null} mode={mode} defaultOpen />
              ) : (
                <DetailsCard title="Vessel" headingId="vessel-snapshot-heading" className="space-y-2.5">
                  <div className="text-sm font-semibold text-tideline-abyss">
                    {detail.vesselSnapshot?.name || "—"}
                  </div>
                  <dl className="grid grid-cols-1 gap-x-4 gap-y-2 text-sm sm:grid-cols-2">
                    {detail.vesselSnapshot?.type && (
                      <div>
                        <dt className="text-xs font-medium text-tideline-muted">Type</dt>
                        <dd className="font-medium text-tideline-abyss">{detail.vesselSnapshot.type}</dd>
                      </div>
                    )}
                    {detail.vesselSnapshot?.loaFt != null && (
                      <div>
                        <dt className="text-xs font-medium text-tideline-muted">LOA</dt>
                        <dd className="tideline-tabular font-medium text-tideline-abyss">
                          {detail.vesselSnapshot.loaFt} ft
                        </dd>
                      </div>
                    )}
                    {detail.vesselSnapshot?.draftFt != null && (
                      <div>
                        <dt className="text-xs font-medium text-tideline-muted">Draft</dt>
                        <dd className="tideline-tabular font-medium text-tideline-abyss">
                          {detail.vesselSnapshot.draftFt} ft
                        </dd>
                      </div>
                    )}
                  </dl>
                  <div className="text-xs text-tideline-muted">Submitted details (no linked vessel).</div>
                </DetailsCard>
              )}
            </>
          ) : (
            <>
              <InsuranceSection view={view} asAdmin={asAdmin} viewerIsHolder={viewerIsHolder} />
              {!asAdmin && view.phase === "application" && viewerIsHolder && (
                <ReviewYourInfo view={view} brand={brand} />
              )}
            </>
          )}
        </>
      }
      right={
        <>
          {isWaitlistPhase && !asAdmin && viewerIsHolder && view.status === "offered" && view.applicationId && (
            <CustomerOfferResponseCard
              applicationId={view.applicationId}
              locationLabel={view.location?.label}
              isMooring={view.location?.kind === "mooring"}
              onChanged={load}
            />
          )}
          {(isWaitlistPhase || (view.offerHistory?.length ?? 0) > 0) && (
            <WaitlistOfferHistoryCard offerHistory={view.offerHistory ?? []} />
          )}
          {view.phase === "application" && (view.outstanding?.length ?? 0) > 0 && (
            <OutstandingRequirements
              items={view.outstanding ?? []}
              editable={viewerIsHolder}
              brand={brand}
              onSaved={() => void load()}
            />
          )}
          {asAdmin && detail && (
            <AdminReview
              detail={detail}
              mapData={mapData}
              hmFields={hmFields}
              brand={brand}
              onChanged={() => void load()}
              onEditProfile={() => setEditingProfile(true)}
            />
          )}
          {asAdmin && <RecordPermitPanel view={view} brand={brand} onChanged={load} />}
          {!asAdmin && <RenewPanel view={view} brand={brand} onRenewed={() => void load()} />}
          {!asAdmin && <RecordCost view={view} brand={brand} onPaid={() => void load()} />}
          {asAdmin && view.permitId && (
            <div className="space-y-3">
              <div className="flex justify-end">
                <Button size="sm" variant="secondary" onClick={() => setShowLogEntry((v) => !v)}>
                  {showLogEntry ? "Close composer" : "Log entry"}
                </Button>
              </div>
              {showLogEntry && (
                <LogEntryComposer
                  fixedSubject={{
                    kind: "permit",
                    id: view.permitId,
                    label: view.permitNumber ? `Permit #${view.permitNumber}` : "Permit",
                  }}
                  onCreated={() => {
                    setShowLogEntry(false);
                    void load();
                  }}
                  onCancel={() => setShowLogEntry(false)}
                />
              )}
            </div>
          )}
          <RecordHistory
            activity={view.activity ?? []}
            mode={mode}
            applicationId={view.applicationId}
            viewerIsHolder={viewerIsHolder}
            holderName={view.holderName}
            awaitingApplicant={view.status === "awaiting_applicant"}
            scope={recordScope}
            omitIds={recordOmitIds}
            subjects={recordSubjects}
            onPosted={() => void load()}
          />
        </>
      }
    />
  );
}
