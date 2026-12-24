import { useCallback, useEffect, useRef, useState } from "react";
import { Link, useLocation, useParams } from "react-router";
import type { components } from "@harbor/core";
import { usePageTitle } from "../usePageTitle";
import { Logbook } from "../activity/Logbook";
import { api } from "../auth/csrf";
import { useFlash } from "../flash/FlashProvider";
import { resolveReturnTo } from "../lib/indexUrlState";
import { serverField, serverMessage } from "../lib/apiCall";
import { depthUnitOf, formatDepth, formatOffsetDistance } from "../lib/depthUnits";
import { formatDay, formatMoment } from "../lib/format";
import { FieldError, useFormErrors } from "../lib/formErrors";
import { useAutosave } from "../lib/useAutosave";
import { HarborMap, type ObservedPositionOverlay } from "../map/HarborMap";
import { useMapData } from "../map/useMapData";
import {
  MOORING_PHYSICAL_STATE_LABELS,
  MOORING_PHYSICAL_STATE_OPTIONS,
  MOORING_STATUS_LABELS,
  mooringPhysicalStateLabel,
  type MooringPhysicalState,
} from "../map/featureStyles";
import { useTenant } from "../tenant/TenantThemeProvider";
import { DetailsCard, DetailsLayout } from "../tideline/DetailsLayout";
import {
  FactsBox,
  type FactsBoxContact,
  type FactsBoxFact,
  type FactsBoxStatusItem,
} from "../tideline/FactsBox";
import {
  StateBannerGroup,
  useDetailsCapabilities,
  type StateBannerAction,
  type StateBannerItem,
} from "../tideline/StateBanner";
import { StateGlyph, stateForDomainStatus, type TidelineState } from "../tideline/StateGlyph";
import { SaveStatus } from "../ui/SaveStatus";
import {
  InspectionForm,
  type MooringInspection,
  type MooringInspectionSummary,
} from "./InspectionForm";
import { useRecordDraft } from "../nav/recordDraftStore";
import {
  MooringLogbookHistory,
  inspectionSummaryDisplay,
} from "./MooringLogbookHistory";
import { MooringFields } from "./MooringFields";
import { MooringPhotos, type MooringPhotoController } from "./MooringPhotos";
import { PositionCheckForm } from "./PositionCheckForm";
import { mooringPhotoUrl, type MooringPhoto } from "./uploadMooringPhoto";
import { MentionText } from "../ui/MentionText";

type Mooring = components["schemas"]["Mooring"];
type PositionCheck = components["schemas"]["PositionCheck"];

const POSITION_SOURCE_LABELS: Readonly<Record<PositionCheck["source"], string>> = {
  gps: "GPS",
  survey: "Survey",
  dive: "Dive",
  manual: "Manual",
  other: "Other",
};

function extractPointCoords(geom: Record<string, unknown> | undefined): { lng: number; lat: number } | null {
  if (!geom || geom.type !== "Point" || !Array.isArray(geom.coordinates)) return null;
  const [lng, lat] = geom.coordinates as unknown[];
  if (typeof lng !== "number" || typeof lat !== "number") return null;
  if (!Number.isFinite(lng) || !Number.isFinite(lat)) return null;
  return { lng, lat };
}

function mooringStatusLabel(status: string): string {
  return status in MOORING_STATUS_LABELS
    ? MOORING_STATUS_LABELS[status as keyof typeof MOORING_STATUS_LABELS]
    : status || MOORING_STATUS_LABELS.default;
}

function mooringTidelineState(status: string): TidelineState {
  const mapped = stateForDomainStatus(status);
  if (mapped) return mapped;
  switch (status) {
    case "applied_for":
      return "asked_for";
    case "expired_reserved":
      return "in_grace";
    case "expired":
    case "derelict":
      return "lapses_soon";
    case "inactive":
    case "removed":
    default:
      return "open";
  }
}

function mooringPhysicalTidelineState(physicalState: string): TidelineState {
  switch (physicalState) {
    case "set_in_service":
      return "held";
    case "out_of_water":
      return "in_grace";
    case "damaged":
    case "derelict":
      return "lapses_soon";
    case "planned":
    case "removed":
    case "unknown":
    default:
      return "open";
  }
}

function normalizePhysicalState(value: unknown): MooringPhysicalState {
  const key = String(value ?? "");
  return key in MOORING_PHYSICAL_STATE_LABELS ? (key as MooringPhysicalState) : "unknown";
}

function isUnpermittedStatus(status: string): boolean {
  return status === "available" || status === "expired" || status === "inactive";
}

function isCheckOffPosition(check: PositionCheck): boolean {
  return check.offPosition && !check.adoptedAt;
}

/**
 * MooringPage shows one mooring record in the Tideline Details layout for Admins.
 */
export default function MooringPage() {
  usePageTitle("Mooring");
  const { id = "" } = useParams<{ id: string }>();
  const flash = useFlash();
  const tenant = useTenant();
  const brand = tenant?.theme.primaryColor ?? "#0f172a";
  const capabilities = useDetailsCapabilities();
  const { data: mapData, loading: mapLoading, refetch: refetchMap } = useMapData();
  const unit = depthUnitOf(mapData?.settings.depthUnit);
  const { draft: mooringDraft, setPlacementDraft } = useRecordDraft(id ? `mooring:${id}` : null);
  const latestMooringDraftRef = useRef(mooringDraft);
  latestMooringDraftRef.current = mooringDraft;

  const [mooring, setMooring] = useState<Mooring | null>(null);
  const [state, setState] = useState<"loading" | "ready" | "missing" | "error">("loading");
  const [physicalStateDraft, setPhysicalStateDraft] = useState<MooringPhysicalState>("unknown");
  const physicalStateDraftRef = useRef<MooringPhysicalState>("unknown");
  const photoController = useRef<MooringPhotoController>(null);
  const addPhotosButton = useRef<HTMLButtonElement>(null);
  const [photos, setPhotos] = useState<MooringPhoto[]>([]);
  const [feedRevision, setFeedRevision] = useState(0);
  const [inspectionSummary, setInspectionSummary] = useState<MooringInspectionSummary | null>(null);
  const [inspections, setInspections] = useState<MooringInspection[]>([]);
  const [inspectionsStatus, setInspectionsStatus] = useState<"loading" | "ready" | "error">("loading");
  const [inspectionFormMode, setInspectionFormMode] = useState<
    { kind: "create" } | { kind: "correct"; inspection: MooringInspection } | null
  >(() =>
    mooringDraft?.inspection?.open && mooringDraft.inspection.mode === "create"
      ? { kind: "create" }
      : null,
  );
  const [positionChecks, setPositionChecks] = useState<PositionCheck[]>([]);
  const [checksState, setChecksState] = useState<"idle" | "loading" | "ready" | "error">("idle");
  const [inspectedCheckId, setInspectedCheckId] = useState<string | null>(null);
  const [showObservedOverlay, setShowObservedOverlay] = useState(true);
  const [showCheckForm, setShowCheckForm] = useState(false);

  const fieldErrors = useFormErrors();
  const loadVersion = useRef(0);
  const inspectionsLoadVersion = useRef(0);
  const checksLoadVersion = useRef(0);
  const hasLoaded = useRef(false);

  const savePhysicalState = useCallback(async () => {
    if (!id) return { ok: false, error: "Could not save physical state." };
    const nextPhysicalState = physicalStateDraftRef.current;
    const res = await api.PUT("/admin/moorings/{id}", {
      params: { path: { id } },
      body: { physicalState: nextPhysicalState },
    });
    if (!res.response.ok) {
      const msg = serverMessage(res.error) ?? "Could not save physical state.";
      const field = serverField(res.error);
      if (field === "physicalState") {
        fieldErrors.setFieldError("physicalState", msg);
        return { ok: false, error: "Could not save physical state." };
      }
      if (field) fieldErrors.setFieldError(field, msg);
      return { ok: false, error: msg };
    }
    fieldErrors.clearAll();
    setMooring((prev) => (prev ? { ...prev, physicalState: nextPhysicalState } : prev));
    void refetchMap();
    return { ok: true };
  }, [fieldErrors, id, refetchMap]);

  const physicalStateAutosave = useAutosave({
    save: savePhysicalState,
  });
  const resetAutosaveRef = useRef(physicalStateAutosave.reset);
  resetAutosaveRef.current = physicalStateAutosave.reset;
  const clearErrorsRef = useRef(fieldErrors.clearAll);
  clearErrorsRef.current = fieldErrors.clearAll;

  const load = useCallback(async () => {
    const version = ++loadVersion.current;
    if (!id) {
      setState("missing");
      return;
    }
    const failed = (status?: number) => {
      if (status === 403 || status === 404) setState("missing");
      else if (hasLoaded.current) flash.error("Mooring details could not be refreshed.");
      else setState("error");
    };
    try {
      const res = await api.GET("/admin/moorings/{id}", {
        params: { path: { id } },
      });
      if (version !== loadVersion.current) return;
      if (!res.response.ok || !res.data) {
        failed(res.response.status);
        return;
      }
      const nextPhysical = normalizePhysicalState(res.data.physicalState);
      setMooring(res.data);
      setPhysicalStateDraft(nextPhysical);
      physicalStateDraftRef.current = nextPhysical;
      clearErrorsRef.current();
      resetAutosaveRef.current();
      hasLoaded.current = true;
      setState("ready");
    } catch {
      if (version === loadVersion.current) failed();
    }
  }, [flash, id]);

  const loadInspections = useCallback(async () => {
    const version = ++inspectionsLoadVersion.current;
    if (!id || !capabilities.isTownAdmin) {
      setInspectionSummary(null);
      setInspections([]);
      setInspectionsStatus("ready");
      return;
    }
    setInspectionsStatus((prev) => (prev === "error" ? "loading" : prev));
    try {
      const res = await api.GET("/admin/moorings/{id}/inspections", {
        params: { path: { id }, query: { includeSuperseded: true } },
      });
      if (version !== inspectionsLoadVersion.current) return;
      if (!res.response.ok || !res.data) {
        setInspectionsStatus("error");
        return;
      }
      setInspectionSummary(res.data.summary);
      setInspections(res.data.inspections);
      setInspectionsStatus("ready");
    } catch {
      if (version === inspectionsLoadVersion.current) {
        setInspectionsStatus("error");
      }
    }
  }, [capabilities.isTownAdmin, id]);

  const loadPositionChecks = useCallback(async () => {
    const version = ++checksLoadVersion.current;
    if (!id || !capabilities.isTownAdmin) {
      setPositionChecks([]);
      setChecksState("idle");
      return;
    }
    setChecksState("loading");
    try {
      const res = await api.GET("/admin/moorings/{id}/position-checks", {
        params: { path: { id } },
      });
      if (version !== checksLoadVersion.current) return;
      if (!res.response.ok || !Array.isArray(res.data)) {
        setChecksState("error");
        return;
      }
      const sorted = [...res.data].sort((a, b) => b.observedAt.localeCompare(a.observedAt));
      setPositionChecks(sorted);
      setInspectedCheckId((prev) =>
        prev && sorted.some((c) => c.id === prev) ? prev : (sorted[0]?.id ?? null),
      );
      setChecksState("ready");
    } catch {
      if (version === checksLoadVersion.current) {
        setChecksState("error");
      }
    }
  }, [capabilities.isTownAdmin, id]);

  useEffect(() => {
    hasLoaded.current = false;
    setState("loading");
    setMooring(null);
    setPhotos([]);
    setFeedRevision(0);
    setPhysicalStateDraft("unknown");
    physicalStateDraftRef.current = "unknown";
    const savedInspection = latestMooringDraftRef.current?.inspection;
    setInspectionFormMode(
      savedInspection?.open && savedInspection.mode === "create"
        ? { kind: "create" }
        : null,
    );
    setShowCheckForm(false);
    setInspectedCheckId(null);
    setShowObservedOverlay(true);
    clearErrorsRef.current();
    resetAutosaveRef.current();
    void load();
    return () => {
      ++loadVersion.current;
    };
  }, [load]);

  useEffect(() => {
    if (inspectionsStatus !== "ready") return;
    const saved = latestMooringDraftRef.current?.inspection;
    if (!saved?.open || saved.mode !== "correct" || !saved.initialInspectionId) return;
    const target = inspections.find((item) => item.id === saved.initialInspectionId);
    if (target) {
      setInspectionFormMode((prev) =>
        prev?.kind === "correct" && prev.inspection.id === target.id
          ? prev
          : { kind: "correct", inspection: target },
      );
    }
  }, [inspections, inspectionsStatus]);

  const prevCommittedRef = useRef<{ id: string; revision: number }>({
    id,
    revision: mooringDraft?.committedRevision ?? 0,
  });

  useEffect(() => {
    const rev = mooringDraft?.committedRevision ?? 0;
    if (prevCommittedRef.current.id !== id) {
      prevCommittedRef.current = { id, revision: rev };
      return;
    }
    if (rev <= prevCommittedRef.current.revision) return;
    prevCommittedRef.current = { id, revision: rev };
    const committedGeom = mooringDraft?.committedGeom;
    if (committedGeom) {
      setMooring((prev) =>
        prev
          ? {
              ...prev,
              geom: {
                type: committedGeom.type,
                coordinates: [...committedGeom.coordinates],
              },
            }
          : prev,
      );
    }
    void load();
    void refetchMap();
    setFeedRevision((n) => n + 1);
  }, [id, load, mooringDraft?.committedGeom, mooringDraft?.committedRevision, refetchMap]);

  useEffect(() => {
    setInspectionSummary(null);
    setInspections([]);
    setInspectionsStatus(capabilities.isTownAdmin ? "loading" : "ready");
    void loadInspections();
    return () => {
      ++inspectionsLoadVersion.current;
    };
  }, [capabilities.isTownAdmin, loadInspections]);

  useEffect(() => {
    if (state !== "ready" || !capabilities.isTownAdmin) {
      if (!capabilities.isTownAdmin) {
        setPositionChecks([]);
        setChecksState("idle");
      }
      return;
    }
    void loadPositionChecks();
    return () => {
      ++checksLoadVersion.current;
    };
  }, [capabilities.isTownAdmin, loadPositionChecks, state]);

  const location = useLocation();
  const returnTo = resolveReturnTo({
    searchParams: location.search,
    state: location.state,
    fallback: "/console/moorings",
  });
  const parentCrumb = returnTo.startsWith("/console/harbor")
    ? { to: returnTo, label: "Harbor settings" }
    : { to: returnTo, label: "Moorings" };

  if (state === "loading") {
    return (
      <DetailsLayout
        breadcrumb={{ parent: parentCrumb, current: "Mooring", loading: true }}
        factsBox={
          <FactsBox
            ariaLabel="Mooring overview"
            status="loading"
            title="Mooring"
            loadingMessage="Loading mooring details…"
          />
        }
      />
    );
  }

  if (state === "missing") {
    return (
      <DetailsLayout
        breadcrumb={{ parent: parentCrumb, current: "Mooring" }}
        factsBox={
          <FactsBox
            ariaLabel="Mooring overview"
            status="empty"
            title="Mooring"
            emptyMessage="We could not find this mooring."
          />
        }
      />
    );
  }

  if (state === "error" || !mooring) {
    return (
      <DetailsLayout
        breadcrumb={{ parent: parentCrumb, current: "Mooring" }}
        factsBox={
          <FactsBox
            ariaLabel="Mooring overview"
            status="error"
            title="Mooring"
            errorMessage="Mooring details could not be loaded."
            retryLabel="Try again"
            onRetry={() => {
              setState("loading");
              void load();
            }}
          />
        }
      />
    );
  }

  const displayLabel = mooring.label?.trim() || "Mooring";
  const coords = extractPointCoords(mooring.geom);
  const coordsText = coords ? `${coords.lat.toFixed(5)}, ${coords.lng.toFixed(5)}` : "—";
  const radiusText =
    mooring.reservedRadiusM != null ? formatDepth(mooring.reservedRadiusM, unit) : "—";
  const statusLabel = mooringStatusLabel(mooring.status);
  const physicalLabel = mooringPhysicalStateLabel(mooring.physicalState) ?? "Unknown";
  const openMapTo = coords
    ? `/?lng=${encodeURIComponent(String(coords.lng))}&lat=${encodeURIComponent(String(coords.lat))}`
    : "/";

  const latestCheck = positionChecks[0] ?? null;
  const inspectedCheck =
    positionChecks.find((c) => c.id === inspectedCheckId) ?? latestCheck;
  const inspectedCoords = inspectedCheck
    ? extractPointCoords(inspectedCheck.observedGeom)
    : null;
  const inspectedCoordsText = inspectedCoords
    ? `${inspectedCoords.lat.toFixed(5)}, ${inspectedCoords.lng.toFixed(5)}`
    : null;

  const observedOverlay: ObservedPositionOverlay | null =
    capabilities.isTownAdmin && showObservedOverlay && inspectedCheck && inspectedCoords
      ? {
          id: inspectedCheck.id,
          lng: inspectedCoords.lng,
          lat: inspectedCoords.lat,
          permittedLng: coords?.lng,
          permittedLat: coords?.lat,
          offPosition: isCheckOffPosition(inspectedCheck),
          distanceM: inspectedCheck.distanceM,
          toleranceM: inspectedCheck.toleranceM,
          accuracyM: inspectedCheck.accuracyM,
          source: inspectedCheck.source,
          observedAt: inspectedCheck.observedAt,
          label: displayLabel,
        }
      : null;

  const banners: StateBannerItem[] = [];
  if (mooring.removedAt) {
    banners.push({
      id: "removed-mooring",
      tone: "neutral",
      role: "note",
      ariaLabel: "Archived mooring",
      title: `Archived on ${formatDay(mooring.removedAt.slice(0, 10))}`,
      description: "This mooring is archived and does not show on active maps.",
    });
  } else if (isUnpermittedStatus(mooring.status)) {
    const availabilityActions: StateBannerAction[] = [];
    if (capabilities.permitsEnabled) {
      availabilityActions.push({
        label: "Issue a permit",
        to: `/console/issue?mooring=${encodeURIComponent(mooring.id)}`,
        variant: "primary",
      });
    }
    if (capabilities.waitlistsEnabled) {
      availabilityActions.push({
        label: "Offer",
        to: "/console/permits?tab=waitlists",
        variant: capabilities.permitsEnabled ? "secondary" : "primary",
      });
    }
    banners.push({
      id: "mooring-available",
      tone: "action",
      role: "note",
      ariaLabel: "Mooring availability",
      glyphState: "open",
      title: mooring.status === "available" ? "Available for a permit" : "No active permit",
      description: "This mooring has no active permit. Issue a permit or offer it from the waitlist.",
      actions: availabilityActions,
    });
  }

  const inspectionDisplay = inspectionSummary
    ? inspectionSummaryDisplay(inspectionSummary)
    : null;
  const nextInspectionDueText = inspectionDisplay
    ? inspectionDisplay.nextDueText
    : inspectionsStatus === "loading"
      ? "Loading…"
      : "—";

  const facts: FactsBoxFact[] = [
    { key: "label", label: "Label:", value: displayLabel, mono: true },
    { key: "coordinates", label: "Coordinates:", value: coordsText, tabular: true },
    { key: "radius", label: "Reserved radius:", value: radiusText, tabular: true },
    ...(capabilities.isTownAdmin
      ? [
          {
            key: "nextInspectionDue",
            label: "Next inspection due:",
            value: nextInspectionDueText,
            tabular: true,
          },
        ]
      : []),
  ];
  if (capabilities.isTownAdmin && latestCheck) {
    facts.push({
      key: "observedOffset",
      label: "Observed offset:",
      value: formatOffsetDistance(latestCheck.distanceM, unit),
      tabular: true,
    });
  }

  const contacts: FactsBoxContact[] | undefined = mooring.ownerUserId
    ? [
        {
          key: "holder",
          label: "Holder",
          text: "View person record",
          kind: "link",
          to: `/console/users/${mooring.ownerUserId}`,
        },
      ]
    : undefined;

  const physicalError = fieldErrors.errors.physicalState;
  const canEditFields = capabilities.isTownAdmin && !mooring.removedAt;
  const photoMode = capabilities.isTownAdmin ? "admin" : "personal";
  const leadPhoto = photos[0] ?? null;

  const statusGlyphs: FactsBoxStatusItem[] = [
    {
      key: "status",
      state: mooringTidelineState(mooring.status),
      label: statusLabel,
    },
    {
      key: "physicalState",
      state: mooringPhysicalTidelineState(mooring.physicalState),
      label: `Physical: ${physicalLabel}`,
    },
    ...(capabilities.isTownAdmin && inspectionDisplay
      ? [
          {
            key: "inspection",
            state: inspectionDisplay.state,
            label: inspectionDisplay.label,
          },
        ]
      : []),
  ];
  if (capabilities.isTownAdmin && checksState === "ready") {
    if (latestCheck) {
      const off = isCheckOffPosition(latestCheck);
      statusGlyphs.push({
        key: "positionCheck",
        state: off ? "lapses_soon" : "held",
        label: off ? "Off position" : "On position",
      });
    } else {
      statusGlyphs.push({
        key: "positionCheck",
        state: "open",
        label: "Position: Unchecked",
      });
    }
  }

  const handlePositionCheckRecorded = (saved: PositionCheck) => {
    setPositionChecks((prev) => {
      const rest = prev.filter((c) => c.id !== saved.id);
      return [saved, ...rest].sort((a, b) => b.observedAt.localeCompare(a.observedAt));
    });
    setChecksState("ready");
    setInspectedCheckId(saved.id);
    setShowObservedOverlay(true);
    setShowCheckForm(false);
    setFeedRevision((n) => n + 1);
    void refetchMap();
    void loadPositionChecks();
  };

  const showInspectionErr = capabilities.isTownAdmin && inspectionsStatus === "error";
  const showChecksErr = capabilities.isTownAdmin && checksState === "error";
  const showChecksLoading = capabilities.isTownAdmin && checksState === "loading";

  const factsSummarySlot =
    showInspectionErr || showChecksErr || showChecksLoading ? (
      <div className="space-y-1.5">
        {showInspectionErr && (
          <div role="alert" className="flex flex-wrap items-center gap-2 text-xs text-red-700">
            <span>Inspection status unavailable.</span>
            <button
              type="button"
              onClick={() => void loadInspections()}
              className="inline-flex min-h-9 items-center rounded-md border border-tideline-line bg-tideline-paper px-2.5 py-1 text-xs font-medium text-tideline-abyss hover:bg-tideline-fog focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta"
            >
              Retry
            </button>
          </div>
        )}
        {showChecksErr && (
          <div role="alert" className="flex flex-wrap items-center gap-2 text-xs text-tideline-abyss">
            <span>Position check status could not be loaded.</span>
            <button
              type="button"
              onClick={() => void loadPositionChecks()}
              className="inline-flex min-h-9 items-center rounded-md border border-tideline-line bg-tideline-paper px-2.5 py-1 text-xs font-medium text-tideline-abyss transition-colors hover:bg-tideline-fog focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta motion-reduce:transition-none"
            >
              Try again
            </button>
          </div>
        )}
        {showChecksLoading && (
          <p role="status" className="text-xs text-tideline-slate">
            Loading position checks…
          </p>
        )}
      </div>
    ) : undefined;

  return (
    <DetailsLayout
      breadcrumb={{ parent: parentCrumb, current: displayLabel }}
      actions={
        <Link
          to={openMapTo}
          className="inline-flex min-h-11 items-center justify-center rounded-lg border border-transparent bg-tideline-magenta px-4 py-2 text-xs font-semibold text-white transition-colors hover:bg-tideline-magenta-hover focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta motion-reduce:transition-none"
        >
          Open map
        </Link>
      }
      banner={
        <StateBannerGroup
          includeSupportBanner
          items={banners}
          capabilities={capabilities}
        />
      }
      factsBox={
        <FactsBox
          ariaLabel="Mooring overview"
          title={displayLabel}
          subtitle={mooring.useClass?.trim() || undefined}
          photo={
            leadPhoto ? (
              <button
                type="button"
                aria-label={`Open mooring photo${leadPhoto.caption ? `: ${leadPhoto.caption}` : ""}`}
                className="block rounded-lg focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta"
                onClick={(event) =>
                  void photoController.current?.openPhoto(leadPhoto.id, event.currentTarget)
                }
              >
                <img
                  src={mooringPhotoUrl(photoMode, id, leadPhoto.id, "thumb")}
                  alt={leadPhoto.caption || `Photo of ${displayLabel}`}
                  className="h-40 w-40 shrink-0 rounded-lg border border-tideline-line bg-tideline-fog object-cover"
                />
              </button>
            ) : (
              <div
                role="img"
                aria-label={`No photo of ${displayLabel}`}
                className="flex h-40 w-40 shrink-0 items-center justify-center rounded-lg border border-tideline-line bg-tideline-deep text-tideline-muted"
              >
                <svg
                  viewBox="0 0 24 24"
                  className="h-10 w-10"
                  fill="none"
                  stroke="currentColor"
                  strokeWidth="1.5"
                  aria-hidden="true"
                >
                  <path d="M4 8h3l2-3h6l2 3h3v11H4z" />
                  <circle cx="12" cy="13" r="3.5" />
                </svg>
              </div>
            )
          }
          photoAction={
            canEditFields ? (
              <button
                ref={addPhotosButton}
                type="button"
                aria-haspopup="dialog"
                onClick={(event) => photoController.current?.openUpload(event.currentTarget)}
                className="inline-flex min-h-11 w-full items-center justify-center gap-1.5 rounded-lg border border-transparent bg-tideline-magenta px-3.5 py-2 text-xs font-semibold text-white transition-colors hover:bg-tideline-magenta-hover focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta motion-reduce:transition-none"
              >
                + Add photos
              </button>
            ) : undefined
          }
          facts={facts}
          contacts={contacts}
          statusGlyphs={statusGlyphs}
          headerActions={
            canEditFields && (capabilities.canViewChart || inspectionFormMode?.kind !== "create") ? (
              <div className="flex flex-wrap items-center gap-2">
                {capabilities.canViewChart && (
                  <button
                    type="button"
                    aria-pressed={Boolean(
                      mooringDraft?.placement?.active && mooringDraft.placement.kind === "mooring",
                    )}
                    onClick={() => {
                      const active = Boolean(
                        mooringDraft?.placement?.active &&
                          mooringDraft.placement.kind === "mooring",
                      );
                      if (active) {
                        setPlacementDraft(null);
                        return;
                      }
                      const radiusM =
                        mooring.reservedRadiusM ??
                        mapData?.settings.defaultReservedRadiusM ??
                        15;
                      setPlacementDraft({
                        active: true,
                        kind: "mooring",
                        recordId: mooring.id,
                        label: mooring.label?.trim()
                          ? `Move mooring ${mooring.label.trim()}`
                          : "Move mooring",
                        point: null,
                        radiusM,
                        excludeMooringId: mooring.id,
                        valid: null,
                        validating: false,
                        reasons: [],
                        message: null,
                        submitError: null,
                        submitting: false,
                      });
                    }}
                    className={`inline-flex min-h-11 items-center justify-center rounded-lg border px-4 py-2 text-xs font-semibold transition-colors focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta motion-reduce:transition-none ${
                      mooringDraft?.placement?.active && mooringDraft.placement.kind === "mooring"
                        ? "border-tideline-abyss bg-tideline-abyss text-white"
                        : "border-tideline-line bg-tideline-paper text-tideline-abyss hover:bg-tideline-fog"
                    }`}
                  >
                    Move mooring
                  </button>
                )}
                {inspectionFormMode?.kind !== "create" && (
                  <button
                    type="button"
                    onClick={() => setInspectionFormMode({ kind: "create" })}
                    className="inline-flex min-h-11 items-center justify-center rounded-lg border border-transparent bg-tideline-magenta px-4 py-2 text-xs font-semibold text-white transition-colors hover:bg-tideline-magenta-hover focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta motion-reduce:transition-none"
                  >
                    Log inspection
                  </button>
                )}
              </div>
            ) : undefined
          }
          summarySlot={factsSummarySlot}
        />
      }
      left={
        <>
          <DetailsCard title="Mooring details">
            {capabilities.isTownAdmin && (
              <div className="mb-3 border-b border-tideline-line pb-3">
                <label
                  htmlFor="mooring-physical-state"
                  className="block text-xs font-medium text-tideline-slate"
                >
                  Physical state
                </label>
                <select
                  id="mooring-physical-state"
                  disabled={Boolean(mooring.removedAt)}
                  aria-invalid={Boolean(physicalError)}
                  className={`mt-1.5 min-h-11 w-full rounded-lg border ${physicalError ? "border-red-400" : "border-tideline-line"} bg-tideline-paper px-3 py-2 text-sm font-medium text-tideline-abyss focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta disabled:opacity-50`}
                  value={physicalStateDraft}
                  onChange={(e) => {
                    const next = normalizePhysicalState(e.target.value);
                    setPhysicalStateDraft(next);
                    physicalStateDraftRef.current = next;
                    fieldErrors.clearField("physicalState");
                    void physicalStateAutosave.saveNow();
                  }}
                >
                  {MOORING_PHYSICAL_STATE_OPTIONS.map((ps) => (
                    <option key={ps} value={ps}>
                      {MOORING_PHYSICAL_STATE_LABELS[ps]}
                    </option>
                  ))}
                </select>
                <FieldError msg={physicalError} />
                <div className="mt-1.5">
                  <SaveStatus
                    status={physicalStateAutosave.status}
                    error={physicalStateAutosave.error}
                    onRetry={() => void physicalStateAutosave.retry()}
                  />
                </div>
              </div>
            )}

            <dl className="space-y-2.5 text-sm">
              {!capabilities.isTownAdmin && (
                <div className="flex flex-wrap items-baseline justify-between gap-2">
                  <dt className="text-tideline-muted">Physical state</dt>
                  <dd className="font-medium text-tideline-abyss">{physicalLabel}</dd>
                </div>
              )}
              <div className="flex flex-wrap items-baseline justify-between gap-2">
                <dt className="text-tideline-muted">Permit status</dt>
                <dd className="font-medium text-tideline-abyss">{statusLabel}</dd>
              </div>
              <div className="flex flex-wrap items-baseline justify-between gap-2">
                <dt className="text-tideline-muted">Coordinates</dt>
                <dd className="tideline-tabular font-medium text-tideline-abyss">{coordsText}</dd>
              </div>
              <div className="flex flex-wrap items-baseline justify-between gap-2">
                <dt className="text-tideline-muted">Reserved radius</dt>
                <dd className="tideline-tabular font-medium text-tideline-abyss">{radiusText}</dd>
              </div>
              <div className="flex flex-wrap items-baseline justify-between gap-2">
                <dt className="text-tideline-muted">Rated capacity</dt>
                <dd className="tideline-tabular font-medium text-tideline-abyss">
                  {mooring.ratedCapacityFt != null ? `${mooring.ratedCapacityFt} ft` : "—"}
                </dd>
              </div>
              <div className="flex flex-wrap items-baseline justify-between gap-2">
                <dt className="text-tideline-muted">Use class</dt>
                <dd className="font-medium text-tideline-abyss">{mooring.useClass?.trim() || "—"}</dd>
              </div>
              <div className="flex flex-wrap items-baseline justify-between gap-2">
                <dt className="text-tideline-muted">Season</dt>
                <dd className="font-medium text-tideline-abyss">{mooring.season?.trim() || "—"}</dd>
              </div>
              <div className="flex flex-wrap items-baseline justify-between gap-2">
                <dt className="text-tideline-muted">Transient use</dt>
                <dd className="font-medium text-tideline-abyss">
                  {mooring.transientUse === true ? "Yes" : mooring.transientUse === false ? "No" : "—"}
                </dd>
              </div>
              <div className="flex flex-wrap items-baseline justify-between gap-2">
                <dt className="text-tideline-muted">Mooring ID</dt>
                <dd className="tideline-mono text-xs font-medium text-tideline-slate break-all">
                  {mooring.id}
                </dd>
              </div>
            </dl>
          </DetailsCard>

          <MooringFields
            mooring={mooring}
            canEdit={canEditFields}
            onSaved={(nextFieldValues) => {
              setMooring((prev) => (prev ? { ...prev, fieldValues: nextFieldValues } : prev));
              void refetchMap();
              setFeedRevision((n) => n + 1);
            }}
          />
        </>
      }
      right={
        <>
          <MooringPhotos
            mooringId={id}
            mode={photoMode}
            readOnly={!canEditFields}
            showAddButton={false}
            controllerRef={photoController}
            returnFocusRef={addPhotosButton}
            onPhotosLoaded={setPhotos}
            onChanged={() => {
              setFeedRevision((n) => n + 1);
            }}
          />

          {capabilities.isTownAdmin && (
            <>
              <DetailsCard
                title="Position checks"
                action={
                  !mooring.removedAt ? (
                    <button
                      type="button"
                      aria-expanded={showCheckForm}
                      onClick={() => setShowCheckForm((open) => !open)}
                      className={
                        showCheckForm
                          ? "inline-flex min-h-11 items-center justify-center rounded-lg border border-tideline-line bg-tideline-paper px-3.5 py-2 text-xs font-medium text-tideline-abyss transition-colors hover:bg-tideline-fog focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta motion-reduce:transition-none"
                          : "inline-flex min-h-11 items-center justify-center rounded-lg border border-transparent bg-tideline-magenta px-4 py-2 text-xs font-semibold text-white transition-colors hover:bg-tideline-magenta-hover focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta motion-reduce:transition-none"
                      }
                    >
                      {showCheckForm ? "Close form" : "Record position check"}
                    </button>
                  ) : undefined
                }
              >
                <div className="space-y-4">
                  {showCheckForm && !mooring.removedAt && (
                    <PositionCheckForm
                      mooringId={mooring.id}
                      mooringLabel={displayLabel}
                      permittedCoords={coords}
                      unit={unit}
                      onRecorded={handlePositionCheckRecorded}
                      onCancel={() => setShowCheckForm(false)}
                    />
                  )}

                  <div className="space-y-3">
                    <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-tideline-line bg-tideline-deep px-3 py-2 text-xs">
                      <div className="flex flex-wrap items-center gap-x-4 gap-y-1">
                        <span>
                          <span className="text-tideline-muted">Permitted: </span>
                          <span className="tideline-mono font-medium text-tideline-abyss">{coordsText}</span>
                        </span>
                        {inspectedCoordsText && (
                          <span>
                            <span className="text-tideline-muted">Observed: </span>
                            <span className="tideline-mono font-medium text-tideline-abyss">
                              {inspectedCoordsText}
                            </span>
                          </span>
                        )}
                      </div>

                      <label className="inline-flex min-h-11 cursor-pointer items-center gap-2 text-xs font-medium text-tideline-abyss">
                        <input
                          type="checkbox"
                          checked={showObservedOverlay}
                          disabled={!inspectedCheck}
                          onChange={(e) => setShowObservedOverlay(e.target.checked)}
                          className="h-4 w-4 accent-[#C8197C] disabled:opacity-50"
                        />
                        <span>Show observed point on map</span>
                      </label>
                    </div>

                    {capabilities.canViewChart &&
                      (mapData ? (
                        <HarborMap
                          size="panel"
                          height={260}
                          brand={brand}
                          data={mapData}
                          focus={inspectedCoords ?? coords}
                          observedPosition={observedOverlay}
                          admin
                          label={`Harbor chart for ${displayLabel}`}
                        />
                      ) : mapLoading ? (
                        <p role="status" className="text-sm text-tideline-slate">
                          Loading harbor chart…
                        </p>
                      ) : (
                        <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-tideline-line bg-tideline-deep px-3 py-2 text-xs text-tideline-slate">
                          <span>Harbor chart unavailable.</span>
                          <button
                            type="button"
                            onClick={() => void refetchMap()}
                            className="inline-flex min-h-9 items-center rounded-md border border-tideline-line bg-tideline-paper px-2.5 py-1 text-xs font-medium text-tideline-abyss transition-colors hover:bg-tideline-fog focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta motion-reduce:transition-none"
                          >
                            Retry chart
                          </button>
                        </div>
                      ))}
                  </div>

                  {checksState === "loading" && (
                    <p role="status" className="text-sm text-tideline-slate">
                      Loading position checks…
                    </p>
                  )}

                  {checksState === "error" && (
                    <div role="alert" className="space-y-2.5 rounded-lg border border-tideline-line bg-tideline-deep p-3">
                      <p className="text-sm text-tideline-abyss">Position checks could not be loaded.</p>
                      <button
                        type="button"
                        onClick={() => void loadPositionChecks()}
                        className="inline-flex min-h-11 items-center justify-center rounded-lg border border-tideline-line bg-tideline-paper px-3.5 py-2 text-xs font-medium text-tideline-abyss transition-colors hover:bg-tideline-fog focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta motion-reduce:transition-none"
                      >
                        Try again
                      </button>
                    </div>
                  )}

                  {checksState === "ready" && positionChecks.length === 0 && (
                    <p className="text-sm text-tideline-slate">No position checks recorded yet.</p>
                  )}

                  {checksState === "ready" && positionChecks.length > 0 && (
                    <ul aria-label="Position check history" className="divide-y divide-tideline-line">
                      {positionChecks.map((check) => {
                        const obs = extractPointCoords(check.observedGeom);
                        const obsText = obs ? `${obs.lat.toFixed(5)}, ${obs.lng.toFixed(5)}` : "—";
                        const off = isCheckOffPosition(check);
                        const isInspected = inspectedCheck?.id === check.id;
                        const isShowing = isInspected && showObservedOverlay;

                        return (
                          <li
                            key={check.id}
                            data-position-check-id={check.id}
                            className="flex flex-col gap-3 py-3 first:pt-0 last:pb-0 sm:flex-row sm:items-start sm:justify-between"
                          >
                            <div className="min-w-0 space-y-1.5">
                              <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
                                <StateGlyph
                                  state={off ? "lapses_soon" : "held"}
                                  label={off ? "Off position" : "On position"}
                                  size="sm"
                                />
                                <span className="tideline-tabular text-sm font-semibold text-tideline-abyss">
                                  {formatOffsetDistance(check.distanceM, unit)}
                                </span>
                                <span className="tideline-tabular text-xs text-tideline-slate">
                                  {`Tolerance: ${formatOffsetDistance(check.toleranceM, unit)}`}
                                </span>
                              </div>

                              <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-tideline-slate">
                                <span className="tideline-tabular">{formatMoment(check.observedAt)}</span>
                                <span>{POSITION_SOURCE_LABELS[check.source]}</span>
                                <span className="tideline-mono text-tideline-abyss">{obsText}</span>
                                <span className="tideline-tabular">
                                  {check.accuracyM != null
                                    ? `Accuracy: ±${check.accuracyM.toFixed(1)} m`
                                    : "Accuracy: Not recorded"}
                                </span>
                              </div>

                              {check.notes.trim() !== "" && (
                                <p className="text-xs text-tideline-slate wrap-anywhere"><MentionText text={check.notes} /></p>
                              )}
                            </div>

                            <div className="shrink-0">
                              <button
                                type="button"
                                aria-pressed={isShowing}
                                onClick={() => {
                                  if (isShowing) {
                                    setShowObservedOverlay(false);
                                  } else {
                                    setInspectedCheckId(check.id);
                                    setShowObservedOverlay(true);
                                  }
                                }}
                                className={`inline-flex min-h-11 w-full items-center justify-center rounded-lg border px-3 py-2 text-xs font-medium transition-colors focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta sm:w-auto motion-reduce:transition-none ${
                                  isShowing
                                    ? "border-tideline-abyss bg-tideline-abyss text-white"
                                    : "border-tideline-line bg-tideline-paper text-tideline-abyss hover:bg-tideline-fog"
                                }`}
                              >
                                {isShowing ? "Hide on map" : "Inspect on map"}
                              </button>
                            </div>
                          </li>
                        );
                      })}
                    </ul>
                  )}
                </div>
              </DetailsCard>

              <Logbook
                key={id}
                scope={{ kind: "mooring", id }}
                refreshKey={feedRevision || undefined}
                depthUnit={unit}
                showPeople={false}
                before={
                  inspectionFormMode ? (
                    <div className="mb-4">
                      <InspectionForm
                        key={
                          inspectionFormMode.kind === "correct"
                            ? `${id}:correct-${inspectionFormMode.inspection.id}`
                            : `${id}:create`
                        }
                        mooringId={id}
                        mode={inspectionFormMode.kind}
                        initialInspection={
                          inspectionFormMode.kind === "correct"
                            ? inspectionFormMode.inspection
                            : undefined
                        }
                        onSaved={(record) => {
                          const priorId =
                            inspectionFormMode.kind === "correct"
                              ? inspectionFormMode.inspection.id
                              : null;
                          setInspectionSummary(record.summary);
                          setInspections((prev) => {
                            const updated = prev.map((item) =>
                              priorId && item.id === priorId
                                ? {
                                    ...item,
                                    supersededAt: record.inspection.createdAt,
                                    supersededById: record.inspection.id,
                                  }
                                : item,
                            );
                            return [
                              record.inspection,
                              ...updated.filter((item) => item.id !== record.inspection.id),
                            ];
                          });
                          setInspectionFormMode(null);
                          setFeedRevision((n) => n + 1);
                          void loadInspections();
                        }}
                        onCancel={() => setInspectionFormMode(null)}
                      />
                    </div>
                  ) : undefined
                }
                renderItems={(items, filters) => (
                  <MooringLogbookHistory
                    mooringId={id}
                    inspections={inspections}
                    inspectionsStatus={inspectionsStatus}
                    onRetryInspections={() => void loadInspections()}
                    activities={items}
                    filters={filters}
                    isTownAdmin={capabilities.isTownAdmin}
                    canCorrect={canEditFields}
                    correctingId={
                      inspectionFormMode?.kind === "correct"
                        ? inspectionFormMode.inspection.id
                        : null
                    }
                    depthUnit={unit}
                    onCorrect={(inspection) =>
                      setInspectionFormMode({ kind: "correct", inspection })
                    }
                  />
                )}
              />
            </>
          )}
        </>
      }
    />
  );
}
