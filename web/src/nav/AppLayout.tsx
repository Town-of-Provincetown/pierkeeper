import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type CSSProperties,
  type RefObject,
} from "react";
import { Outlet, useLocation, useNavigate } from "react-router";
import type { Tenant } from "@harbor/core";
import { useAuth } from "../auth/AuthProvider";
import { TwoFactorGate } from "../auth/TwoFactorGate";
import { FeedbackButton } from "../feedback/FeedbackButton";
import { activityBounds } from "../lib/geoBounds";
import type { FlyToTarget, FrameMapOptions } from "../map/frameStore";
import type { RecordMarks } from "../map/recordMarks";
import type { SelectedMooringInfo } from "../map/HarborMap";
import type { MapPin } from "../map/HarborMap";
import { findOverlappingMooringIds, validatePlacementPoint } from "../map/placementValidation";
import { ChartPickBar, ChartPickProvider, useChartPick, useChartPickOptions } from "./chartPick";
import { ChartPlacementBar, draftKeyForSelectedRecord } from "./ChartPlacementBar";
import { useOptionalRecordDraftStore, useRecordDraft } from "./recordDraftStore";
import { useFrameTowns, useReadFrameView, useViewerMemberships } from "../map/MapFrame";
import type { StartView } from "../map/startView";
import { useFrameHost } from "../map/useFrameMap";
import { useMapData } from "../map/useMapData";
import { useTenant } from "../tenant/TenantThemeProvider";
import { ChartBackdrop } from "../tideline/ChartBackdrop";
import { AdminSidebar } from "./AdminNav";
import { ConsoleGrip } from "./ConsoleGrip";
import { ConsoleTopPill } from "./ConsoleTopPill";
import {
  canAccessConsole,
  ConsoleProvider,
  isDetailOnlyPosition,
  isSidePosition,
  useConsole,
  type ConsolePosition,
} from "./consoleState";
import { framePadding, RECORD_MAX_ZOOM, recordsBbox, showsWell } from "./chartFrame";
import { ChartRecordsProvider, useConsoleChartView, type ConsoleChartView, usePageOwnsSidePanel } from "./chartRecords";
import { ConsoleInView } from "./ConsoleInView";
import { ImpersonationBar } from "./ImpersonationBar";
import { ResidentBar } from "./ResidentBar";
import { navAreaForPath, type NavArea } from "./navLinks";

const NEW_ENGLAND: StartView = { center: [-70.9, 43.2], zoom: 6 };

// Customer routes that open as a Depth 2 Glass Task sheet over the live/frosted chart (#347).
export function isCustomerSheetPath(pathname: string): boolean {
  const clean = pathname.length > 1 ? pathname.replace(/\/+$/, "") : pathname;
  return (
    clean === "/account" ||
    clean.startsWith("/account/") ||
    clean === "/applications" ||
    clean.startsWith("/applications/") ||
    clean === "/permits" ||
    clean.startsWith("/permits/") ||
    clean === "/invoices" ||
    clean.startsWith("/invoices/")
  );
}

// The path decides the area (navAreaForPath). The one override is "none": a page with
// its own header (the marketing page) hides the bar. The layout owns the value.
const AreaOverride = createContext<(area: NavArea | null) => void>(() => {});

// useNavArea("none") hides the navigation for the current page; null keeps the default.
// It never moves a page into the other area: the URL alone decides that, so a click never
// changes a person's context by surprise. The override ends when the page unmounts.
export function useNavArea(area: "none" | null) {
  const set = useContext(AreaOverride);
  useEffect(() => {
    set(area);
    return () => set(null);
  }, [area, set]);
}

// The records of the page in the Console, as the chart draws them.
function recordMarksOf(view: ConsoleChartView): RecordMarks | null {
  if (!view) return null;
  const records = view.mode === "list" ? view.records : [view.record];
  return {
    mode: view.mode,
    features: {
      type: "FeatureCollection",
      features: records.flatMap((r) =>
        r.geometries.map((geometry) => ({
          type: "Feature" as const,
          geometry,
          properties: { id: r.id, label: r.label, ...r.mark },
        })),
      ),
    },
  };
}

// useRecordsCamera moves the chart when the Console shows other records, or moves to another
// position. The records then show in the part of the chart that the Console does not cover. The
// camera stays where it is when that part shows them well already.
function useRecordsCamera(view: ConsoleChartView, position: ConsolePosition, ready: boolean): FlyToTarget | null {
  const readView = useReadFrameView();
  const [target, setTarget] = useState<FlyToTarget | null>(null);
  const seq = useRef(0);
  const box = useMemo(() => recordsBbox(view), [view]);
  const boxKey = box ? box.join(",") : "";
  useEffect(() => {
    // Full covers the chart. The camera moves when the Console leaves Full.
    if (!ready || !box || position === "full") return;
    if (showsWell(box, readView(), position, window.innerWidth)) return;
    seq.current += 1;
    setTarget({
      bbox: box,
      padding: framePadding(position, window.innerWidth, window.innerHeight),
      maxZoom: RECORD_MAX_ZOOM,
      seq: seq.current,
    });
    // The key stands for the box: a new array with the same numbers moves nothing.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [ready, boxKey, position, readView]);
  return target;
}

function TownConsoleChartHost({
  identity,
  brand,
  controlsHidden,
}: {
  identity?: string;
  brand: string;
  controlsHidden: boolean;
}) {
  const { data } = useMapData();
  const { position, selectedRecord, openFromChart, retractAndClearSelection } = useConsole();
  const positionRef = useRef(position);
  positionRef.current = position;
  const selectedMooringId = selectedRecord?.kind === "mooring" ? selectedRecord.id : null;
  const chartView = useConsoleChartView(selectedRecord, data);
  const recordMarks = useMemo(() => recordMarksOf(chartView), [chartView]);
  const flyTo = useRecordsCamera(chartView, position, data !== null);
  const onSelectRecord = useCallback(
    (id: string) => {
      if (chartView?.mode !== "list") return;
      const record = chartView.records.find((r) => r.id === id);
      if (!record?.route) return;
      openFromChart({ kind: chartView.set.kind, id, label: record.label, route: record.route });
    },
    [chartView, openFromChart],
  );

  const activeRecordKey = useMemo(
    () => draftKeyForSelectedRecord(selectedRecord),
    [selectedRecord],
  );
  const store = useOptionalRecordDraftStore();
  const { townSlug, draft, setPlacementDraft } = useRecordDraft(activeRecordKey);
  const activePlacement = draft?.placement && draft.placement.active ? draft.placement : null;
  const placementActive = Boolean(activePlacement);
  const placementActiveRef = useRef(placementActive);
  placementActiveRef.current = placementActive;
  const valSeqRef = useRef(0);

  const onSelectMooring = useCallback(
    (mooring: SelectedMooringInfo) => {
      if (!mooring.id) return;
      openFromChart({
        kind: "mooring",
        id: mooring.id,
        label: mooring.label || mooring.id,
        route: `/console/moorings/${encodeURIComponent(mooring.id)}`,
      });
    },
    [openFromChart],
  );

  const onEmptyWaterClick = useCallback(() => {
    if (placementActiveRef.current) return;
    if (positionRef.current === "visor") {
      retractAndClearSelection();
    }
  }, [retractAndClearSelection]);

  const defaultRadiusM = data?.settings.defaultReservedRadiusM ?? 15;
  const effectiveRadiusM =
    activePlacement?.radiusM && activePlacement.radiusM > 0
      ? activePlacement.radiusM
      : defaultRadiusM;

  const triggerCandidatePlacement = useCallback(
    (lng: number, lat: number) => {
      if (!activeRecordKey || !activePlacement?.active) return;
      const capturedSlug = townSlug;
      const capturedKey = activeRecordKey;
      const seq = ++valSeqRef.current;

      setPlacementDraft((cur) =>
        cur
          ? {
              ...cur,
              point: { lng, lat },
              valid: null,
              validating: true,
              reasons: [],
              message: null,
              submitError: null,
            }
          : cur ?? null,
      );

      void validatePlacementPoint({
        lng,
        lat,
        radiusM: effectiveRadiusM,
        excludeMooringId: activePlacement.excludeMooringId,
        vesselLoaFt: activePlacement.vesselLoaFt,
      })
        .then((res) => {
          if (seq !== valSeqRef.current) return;
          const current = store?.getDraft(capturedSlug, capturedKey)?.placement;
          if (!current?.active || current.point?.lng !== lng || current.point?.lat !== lat) {
            return;
          }
          if (!res) {
            store?.setPlacementDraft(capturedSlug, capturedKey, (cur) =>
              cur
                ? {
                    ...cur,
                    validating: false,
                    valid: false,
                    reasons: [],
                    message: "Could not validate location.",
                  }
                : cur ?? null,
            );
            return;
          }
          store?.setPlacementDraft(capturedSlug, capturedKey, (cur) =>
            cur
              ? {
                  ...cur,
                  validating: false,
                  valid: res.valid,
                  reasons: res.reasons,
                  message: res.message,
                  radiusM: res.radiusM ?? cur.radiusM,
                }
              : cur ?? null,
          );
        })
        .catch(() => {
          if (seq !== valSeqRef.current) return;
          const current = store?.getDraft(capturedSlug, capturedKey)?.placement;
          if (!current?.active || current.point?.lng !== lng || current.point?.lat !== lat) {
            return;
          }
          store?.setPlacementDraft(capturedSlug, capturedKey, (cur) =>
            cur
              ? {
                  ...cur,
                  validating: false,
                  valid: false,
                  reasons: [],
                  message: "Could not validate location.",
                }
              : cur ?? null,
          );
        });
    },
    [
      activePlacement?.active,
      activePlacement?.excludeMooringId,
      activePlacement?.vesselLoaFt,
      activeRecordKey,
      effectiveRadiusM,
      setPlacementDraft,
      store,
      townSlug,
    ],
  );

  const onPinMove = useCallback(
    (lng: number, lat: number) => {
      triggerCandidatePlacement(lng, lat);
    },
    [triggerCandidatePlacement],
  );

  const onPick = useCallback(
    (
      pick:
        | { kind: "point"; lng: number; lat: number }
        | { kind: "mooring"; mooringId: string; status: string },
    ) => {
      if (pick.kind === "mooring") {
        const mooringFeatures =
          (data?.moorings as GeoJSON.FeatureCollection | undefined)?.features ?? [];
        const feat = mooringFeatures.find(
          (f) => String(f.properties?.id ?? "") === pick.mooringId,
        );
        const label = String(feat?.properties?.label ?? pick.mooringId);
        openFromChart({
          kind: "mooring",
          id: pick.mooringId,
          label,
          route: `/console/moorings/${encodeURIComponent(pick.mooringId)}`,
        });
        return;
      }
      triggerCandidatePlacement(pick.lng, pick.lat);
    },
    [data?.moorings, openFromChart, triggerCandidatePlacement],
  );

  const pin: MapPin | null | undefined = useMemo(() => {
    if (!activePlacement) return undefined;
    if (!activePlacement.point) return null;
    return {
      lng: activePlacement.point.lng,
      lat: activePlacement.point.lat,
      radiusM: effectiveRadiusM,
      valid: activePlacement.validating ? null : activePlacement.valid,
      draggable: true,
    };
  }, [activePlacement, effectiveRadiusM]);

  const overlapMooringIds = useMemo(() => {
    if (!activePlacement?.point) return undefined;
    return findOverlappingMooringIds(
      activePlacement.point,
      effectiveRadiusM,
      data?.moorings,
      defaultRadiusM,
      activePlacement.excludeMooringId,
    );
  }, [
    activePlacement?.excludeMooringId,
    activePlacement?.point,
    data?.moorings,
    defaultRadiusM,
    effectiveRadiusM,
  ]);

  const options = useMemo<FrameMapOptions>(
    () => ({
      identity,
      brand,
      layers: "harbor",
      data,
      admin: true,
      controlsHidden,
      selectedMooringId,
      onSelectMooring,
      recordMarks,
      onSelectRecord,
      flyTo,
      onEmptyWaterClick,
      ...(placementActive
        ? {
            pin,
            onPinMove,
            onPick,
            overlapMooringIds,
          }
        : {}),
    }),
    [
      identity,
      brand,
      data,
      controlsHidden,
      selectedMooringId,
      onSelectMooring,
      recordMarks,
      onSelectRecord,
      flyTo,
      onEmptyWaterClick,
      placementActive,
      pin,
      onPinMove,
      onPick,
      overlapMooringIds,
    ],
  );
  const hostSlot = useFrameHost(useChartPickOptions(options, data));
  return <div ref={hostSlot} className="absolute inset-0" />;
}

function ApexConsoleChartHost({
  identity,
  controlsHidden,
}: {
  identity?: string;
  controlsHidden: boolean;
}) {
  const { towns } = useFrameTowns();
  const memberships = useViewerMemberships();
  const fit = useMemo(
    () => activityBounds(towns, memberships?.municipalities ?? []),
    [towns, memberships],
  );
  const options = useMemo<FrameMapOptions>(
    () => ({
      identity,
      brand: "#0f172a",
      layers: "none",
      start: NEW_ENGLAND,
      fit,
      label: "Map of the towns of New England",
      baseStyle: "chart",
      showTownMarks: true,
      controlsHidden,
    }),
    [identity, fit, controlsHidden],
  );
  const hostSlot = useFrameHost(options);
  return <div ref={hostSlot} className="absolute inset-0" />;
}

function ConsoleChartLayer({
  tenant,
  identity,
}: {
  tenant: Tenant | null;
  identity?: string;
}) {
  const { position } = useConsole();
  const isFull = position === "full";
  return (
    <div
      data-console-chart-layer="1"
      aria-hidden={isFull || undefined}
      inert={isFull ? true : undefined}
      className={`fixed inset-x-0 bottom-0 top-[calc(var(--env-banner-h,0px)+var(--impersonation-bar-h,0px))] z-0 overflow-hidden bg-tideline-deep print:hidden ${
        isFull ? "pointer-events-none" : ""
      }`}
    >
      {tenant ? (
        <TownConsoleChartHost
          identity={identity}
          brand={tenant.theme.primaryColor ?? "#0f172a"}
          controlsHidden={isFull}
        />
      ) : (
        <ApexConsoleChartHost identity={identity} controlsHidden={isFull} />
      )}
    </div>
  );
}

function AppLayoutShell({
  area,
  floatingBar,
  customerSheet,
  consoleEnabled,
  consoleChartActive,
  drawerOpen,
  setDrawerOpen,
  barRef,
  layoutStyle,
  closeToChart,
  tenant,
  identity,
}: {
  area: NavArea;
  floatingBar: boolean;
  customerSheet: boolean;
  consoleEnabled: boolean;
  consoleChartActive: boolean;
  drawerOpen: boolean;
  setDrawerOpen: (next: boolean | ((prev: boolean) => boolean)) => void;
  barRef: RefObject<HTMLDivElement | null>;
  layoutStyle?: CSSProperties;
  closeToChart: () => void;
  tenant: Tenant | null;
  identity?: string;
}) {
  const { position, previewPosition, requestPosition, selectedRecord, showInView: showInViewList } = useConsole();
  // While a person chooses a place on Chart, the page that asks stays in view in each position (chartPick.tsx).
  const choosing = !!useChartPick()?.task;
  // Visor, Left side and Right side without a record list the records in view on the chart (#843).
  // A List Page with locations keeps its own controls and rows in Left side and Right side.
  const pageOwnsSidePanel = usePageOwnsSidePanel();
  const showInView =
    isDetailOnlyPosition(position) &&
    selectedRecord === null &&
    !choosing &&
    !(pageOwnsSidePanel && isSidePosition(position));
  const compactRecord = isDetailOnlyPosition(position) && selectedRecord !== null;
  const touchStart = useRef<{ x: number; y: number } | null>(null);
  const shellRef = useRef<HTMLDivElement>(null);
  const panelRef = useRef<HTMLDivElement>(null);
  const gripRef = useRef<HTMLButtonElement>(null);
  const drawerToggleRef = useRef<HTMLButtonElement>(null);

  // A new Console position closes the menu drawer: Half and Full show the menu as a column.
  useEffect(() => setDrawerOpen(false), [position, setDrawerOpen]);

  useEffect(() => {
    if (!drawerOpen && !customerSheet && !(consoleEnabled && area === "admin" && position !== "retracted")) {
      return;
    }
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== "Escape" || e.defaultPrevented) return;
      if (document.querySelector('[role="dialog"][aria-modal="true"]')) return;
      if (drawerOpen) {
        setDrawerOpen(false);
        drawerToggleRef.current?.focus({ preventScroll: true });
        return;
      }
      if (customerSheet) {
        closeToChart();
        return;
      }
      const focusInsidePanel = panelRef.current?.contains(document.activeElement) ?? false;
      requestPosition("retracted");
      if (focusInsidePanel) {
        queueMicrotask(() => gripRef.current?.focus({ preventScroll: true }));
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [
    area,
    customerSheet,
    consoleEnabled,
    position,
    drawerOpen,
    setDrawerOpen,
    closeToChart,
    requestPosition,
  ]);

  if (customerSheet) {
    return (
      <div
        className="tideline-surface tideline-type relative min-h-[calc(100vh-var(--env-banner-h,0px))] overflow-hidden"
        style={layoutStyle}
      >
        <ImpersonationBar barRef={barRef} />
        <div
          aria-hidden="true"
          data-chart-backdrop-wrapper="1"
          className="pointer-events-none fixed inset-x-0 bottom-0 top-[calc(var(--env-banner-h,0px)+var(--impersonation-bar-h,0px))] z-0 overflow-hidden print:hidden"
        >
          <ChartBackdrop />
        </div>
        <div
          data-resident-veil="1"
          onClick={(e) => {
            if (e.target === e.currentTarget) closeToChart();
          }}
          className="tideline-veil-task relative z-20 flex min-h-[calc(100vh-var(--env-banner-h,0px)-var(--impersonation-bar-h,0px))] cursor-pointer flex-col p-0 sm:p-3 lg:p-4 print:min-h-0 print:cursor-default print:bg-transparent print:p-0"
          title="Click frosted chart margin to return to chart"
        >
          <div
            data-resident-sheet="1"
            className="tideline-glass-task relative mx-auto flex h-[calc(100dvh-var(--env-banner-h,0px)-var(--impersonation-bar-h,0px))] w-full max-w-6xl cursor-default flex-col overflow-hidden rounded-none border-0 sm:h-[calc(100dvh-var(--env-banner-h,0px)-var(--impersonation-bar-h,0px)-1.5rem)] sm:rounded-2xl sm:border sm:border-tideline-line lg:h-[calc(100dvh-var(--env-banner-h,0px)-var(--impersonation-bar-h,0px)-2rem)] print:h-auto print:rounded-none print:border-0 print:bg-transparent print:shadow-none"
          >
            <div
              onTouchStart={(e) => {
                const t = e.touches[0];
                if (t) touchStart.current = { x: t.clientX, y: t.clientY };
              }}
              onTouchEnd={(e) => {
                const s = touchStart.current;
                touchStart.current = null;
                const t = e.changedTouches[0];
                if (!s || !t) return;
                if (t.clientY - s.y >= 72 || t.clientX - s.x >= 84) closeToChart();
              }}
              className="flex items-center justify-between border-b border-tideline-line/70 bg-tideline-paper/80 px-3 py-1.5 sm:hidden print:hidden"
            >
              <span aria-hidden="true" className="mx-auto h-1 w-10 rounded-full bg-tideline-line" />
              <button
                type="button"
                onClick={closeToChart}
                className="text-xs font-medium text-tideline-slate hover:text-tideline-abyss"
              >
                Back to chart
              </button>
            </div>
            <ResidentBar onCloseToChart={closeToChart} />
            <div className="relative min-w-0 flex-1 overflow-y-auto bg-tideline-fog/60 print:overflow-visible print:bg-transparent">
              <TwoFactorGate>
                <Outlet />
              </TwoFactorGate>
            </div>
          </div>
        </div>
        <FeedbackButton />
      </div>
    );
  }

  if (area === "admin" && !consoleEnabled) {
    return (
      <div
        className="min-h-[calc(100dvh-var(--env-banner-h,0px))] flex flex-col bg-slate-50"
        style={layoutStyle}
      >
        <ImpersonationBar barRef={barRef} />
        <div className="relative flex flex-1">
          <div className="relative min-w-0 flex-1">
            <TwoFactorGate>
              <Outlet />
            </TwoFactorGate>
          </div>
        </div>
      </div>
    );
  }

  const showFloatingBarAttr = floatingBar || (consoleChartActive && position !== "full");
  const showConsoleShell = consoleEnabled && (area === "admin" || floatingBar);
  const showUnifiedTopPill = floatingBar || showConsoleShell;
  // Half and Full hold the admin menu as a column in the panel. The other positions use a drawer.
  const menuInPanel = area === "admin" && (position === "half" || position === "full");

  return (
    <div
      ref={shellRef}
      style={layoutStyle}
      data-console-shell={showConsoleShell ? "true" : undefined}
      data-console-position={showConsoleShell ? position : undefined}
      data-console-preview={showConsoleShell && previewPosition ? previewPosition : undefined}
      data-console-full={showConsoleShell && position === "full" ? "true" : undefined}
      data-floating-bar={showFloatingBarAttr ? "true" : undefined}
      className={`${
        showConsoleShell ? "tideline-surface tideline-type " : ""
      }min-h-[calc(100dvh-var(--env-banner-h,0px))] relative flex flex-col ${
        consoleChartActive ? "overflow-hidden print:min-h-0 print:overflow-visible" : "bg-slate-50"
      }`}
    >
      <ImpersonationBar key="impersonation" barRef={barRef} />

      {consoleChartActive && (
        <ConsoleChartLayer key="console-chart" tenant={tenant} identity={identity} />
      )}

      {showUnifiedTopPill ? (
        <ConsoleTopPill
          key="console-pill"
          area={area}
          consoleEnabled={consoleEnabled}
          drawerOpen={drawerOpen}
          onToggleDrawer={() => setDrawerOpen((o) => !o)}
          drawerToggleRef={drawerToggleRef}
        />
      ) : (
        area === "resident" && <ResidentBar key="resident-bar" floating={false} />
      )}
      {showConsoleShell && <ConsoleGrip key="console-grip" gripRef={gripRef} shellRef={shellRef} />}
      {consoleEnabled && !menuInPanel && drawerOpen && (
        <div
          key="admin-menu-drawer"
          data-admin-menu-drawer={position === "right" ? "right" : "left"}
          className="fixed inset-x-0 bottom-0 top-[calc(var(--console-top-offset,0px)+4.25rem)] z-[32] print:hidden"
        >
          <AdminSidebar
            drawerOpen
            placement={position === "right" ? "right" : "left"}
            onCloseDrawer={() => {
              setDrawerOpen(false);
              drawerToggleRef.current?.focus({ preventScroll: true });
            }}
          />
        </div>
      )}
      {consoleChartActive && <ChartPlacementBar key="chart-placement-bar" />}
      <ChartPickBar key="chart-pick-bar" />

      {area === "admin" ? (
        position !== "retracted" && (
          <>
            {position === "full" && (
              <div
                aria-hidden="true"
                className="fixed inset-x-0 bottom-0 top-[calc(var(--env-banner-h,0px)+var(--impersonation-bar-h,0px))] z-15 bg-tideline-fog/35 print:hidden"
              />
            )}
            <div
              key="console-panel"
              ref={panelRef}
              data-sheet-card="1"
              data-console-panel="true"
              data-console-panel-position={position}
              className="tideline-surface tideline-type tideline-glass-desk tideline-console-sheet fixed z-20 flex flex-col overflow-hidden border border-tideline-line border-t-[3px] border-t-tideline-abyss transition-[top,height,width,left,right,border-radius] duration-200 ease-out motion-reduce:transition-none print:static print:block print:h-auto print:min-h-0 print:w-full print:overflow-visible print:rounded-none print:border-0 print:bg-transparent print:shadow-none"
            >
              <div className="relative flex min-h-0 flex-1 print:block print:overflow-visible">
                {(position === "half" || position === "full") && (
                  <AdminSidebar
                    drawerOpen={drawerOpen}
                    onCloseDrawer={() => {
                      setDrawerOpen(false);
                      drawerToggleRef.current?.focus({ preventScroll: true });
                    }}
                  />
                )}
                <div className="relative min-w-0 flex-1 overflow-y-auto bg-tideline-fog/60 print:overflow-visible print:bg-transparent">
                  {showInView && <ConsoleInView />}
                  {compactRecord && (
                    <div className="flex items-center border-b border-tideline-line/70 bg-tideline-paper/70 px-3 py-1 print:hidden">
                      <button
                        type="button"
                        onClick={showInViewList}
                        data-console-in-view-back="true"
                        className="inline-flex min-h-9 items-center gap-1 rounded-full px-2 text-xs font-medium text-tideline-slate hover:bg-tideline-fog hover:text-tideline-abyss focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta"
                      >
                        <span aria-hidden="true">←</span> In view on the chart
                      </button>
                    </div>
                  )}
                  {/* The page stays mounted under the list, so its drafts and scroll stay. */}
                  <div className="contents" hidden={showInView || undefined}>
                    <TwoFactorGate>
                      <Outlet />
                    </TwoFactorGate>
                  </div>
                </div>
              </div>
            </div>
          </>
        )
      ) : (
        <div
          key="outlet-wrap"
          className={
            floatingBar && consoleChartActive
              ? "pointer-events-none relative z-10 flex flex-1"
              : "relative flex flex-1"
          }
        >
          <div
            className={
              floatingBar && consoleChartActive
                ? "pointer-events-none relative min-w-0 flex-1"
                : "relative min-w-0 flex-1"
            }
          >
            <TwoFactorGate>
              <Outlet />
            </TwoFactorGate>
          </div>
        </div>
      )}

      {/* The feedback button (#25): in the corner of every page, for a signed-in person. */}
      <FeedbackButton key="feedback" />
    </div>
  );
}

// AppLayout frames every page with the navigation of its area. The page (the Outlet)
// stays at ONE position in the tree across resident/none switches, so a page that hides
// the bar is never unmounted and mounted again by the switch. Admin Console routes render
// in the Tideline Console over one live chart. See docs/design-system/components/Console/.
export function AppLayout() {
  const { pathname, state } = useLocation();
  const navigate = useNavigate();
  const tenant = useTenant();
  const { me, loading: authLoading } = useAuth();
  const [override, setOverride] = useState<NavArea | null>(null);
  const denied = pathname === "/console/moorings/log-inspections" && state?.inspectionDenied;
  const area = denied ? "none" : override ?? navAreaForPath(pathname);
  const cleanPath = pathname.length > 1 ? pathname.replace(/\/+$/, "") : pathname;
  const floatingBar = area === "resident" && (cleanPath === "/" || cleanPath === "/explore");
  const customerSheet = area === "resident" && isCustomerSheetPath(cleanPath);
  const [drawerOpen, setDrawerOpen] = useState(false);
  const barRef = useRef<HTMLDivElement>(null);
  const [barHeightPx, setBarHeightPx] = useState<number | null>(null);

  const consoleEnabled = !authLoading && canAccessConsole(me, tenant);
  const consoleChartActive = consoleEnabled && (area === "admin" || floatingBar);
  const defaultIndexPath = tenant ? "/console/permits?tab=queue" : "/console/authorities";

  // Close the phone drawer on every navigation.
  useEffect(() => setDrawerOpen(false), [pathname]);

  const impersonating = !!me?.impersonation;
  useLayoutEffect(() => {
    const el = barRef.current;
    if (!impersonating || !el) {
      setBarHeightPx(null);
      return;
    }
    const measure = () => {
      const h = Math.round(el.getBoundingClientRect().height);
      if (h > 0) setBarHeightPx(h);
    };
    measure();
    if (typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver(measure);
    ro.observe(el);
    return () => ro.disconnect();
  }, [impersonating]);

  const layoutStyle = impersonating
    ? ({ "--impersonation-bar-h": barHeightPx ? `${barHeightPx}px` : "2.75rem" } as CSSProperties)
    : undefined;

  const closeToChart = useCallback(() => navigate("/"), [navigate]);

  return (
    <AreaOverride value={setOverride}>
      <ConsoleProvider
        enabled={consoleEnabled}
        area={area}
        defaultIndexPath={defaultIndexPath}
      >
        <ChartRecordsProvider>
          <ChartPickProvider enabled={consoleChartActive && !!tenant}>
            <AppLayoutShell
              area={area}
              floatingBar={floatingBar}
              customerSheet={customerSheet}
              consoleEnabled={consoleEnabled}
              consoleChartActive={consoleChartActive}
              drawerOpen={drawerOpen}
              setDrawerOpen={setDrawerOpen}
              barRef={barRef}
              layoutStyle={layoutStyle}
              closeToChart={closeToChart}
              tenant={tenant}
              identity={authLoading ? undefined : me?.id}
            />
          </ChartPickProvider>
        </ChartRecordsProvider>
      </ConsoleProvider>
    </AreaOverride>
  );
}
