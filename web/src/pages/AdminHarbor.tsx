import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { usePageTitle } from "../usePageTitle";
import { Link } from "react-router";
import { useMapData } from "../map/useMapData";
import { HarborMap, type MapPin } from "../map/HarborMap";
import { useTenant } from "../tenant/TenantThemeProvider";
import { api, csrfToken_ } from "../auth/csrf";
import { useFlash } from "../flash/FlashProvider";
import { depthUnitOf, formatDepth, metersToUnit, unitToMeters, type DepthUnit } from "../lib/depthUnits";
import type { components } from "@harbor/core";
import { apiUrl } from "../lib/appBase";
import { serverField, serverMessage } from "../lib/apiCall";
import { formatMoment } from "../lib/format";
import { FieldError, fieldBorder, useFormErrors } from "../lib/formErrors";
import { geo, type Geometry } from "../lib/geojson";
import { trailingThrottle, type Throttled } from "../lib/throttle";
import { useAutosave } from "../lib/useAutosave";
import { findOverlappingMooringIds } from "../map/placementValidation";
import { useMapEditor } from "../map/useMapEditor";
import { CatalogLayerPicker } from "../map/CatalogLayerPicker";
import { useEditorMap } from "../map/useEditorMap";
import { FEATURE_STYLES, MOORING_PHYSICAL_STATE_LABELS, MOORING_PHYSICAL_STATE_OPTIONS, MOORING_STATUS_OPTIONS, MOORING_STATUS_LABELS, PATON_STATUS_MARKERS, patonIsAlertStatus, patonStatusLabel, patonStatusValue, structureKindLabel, type MooringPhysicalState } from "../map/featureStyles";
import { EMPTY_PATON_FORM, PatonFieldsGrid, patonToFormValues, type Paton, type PatonFormValues } from "../patons/shared";
import { Button } from "../ui/Button";
import { Card } from "../ui/Card";
import { RestoreConflictDialog, type RestoreConflict } from "../ui/RestoreConflictDialog";
import { SaveStatus } from "../ui/SaveStatus";
import { Tabs } from "../ui/Tabs";

type Target = "harbor" | "restricted" | "mooring-field" | "mooring" | "paton";
type DepthSurvey = components["schemas"]["DepthSurvey"];
type SonarSurvey = components["schemas"]["SonarSurvey"];
type IngestJob = components["schemas"]["IngestJob"];
type WaterfrontStructure = components["schemas"]["WaterfrontStructure"];
type ArchivedSurveyLayer = components["schemas"]["ArchivedSurveyLayer"];
type PickerUser = { id: string; email: string; displayName?: string | null };
type Harbor = components["schemas"]["Harbor"];
type Area = components["schemas"]["Area"];
type MooringRecord = components["schemas"]["Mooring"];
type SpatialKind = "harbor" | "restricted" | "mooring-field" | "mooring";

const MAX_DESCRIPTION_LEN = 400;
const MAX_SEASON_LEN = 120;
const MAX_VHF_LEN = 40;
const MAX_TARGET_LOA_FT = 1000;
const MAX_DRAFT_FT = 100;
const FEET_TO_METERS = 0.3048;
const runeLen = (s: string) => [...s.trim()].length;

type MooringValidationPreview = {
  valid: boolean;
  reasons: string[];
  message?: string;
  radiusM?: number;
  minDepthM?: number | null;
};

type ValidateCandidateArgs = {
  lng: number;
  lat: number;
  loaRaw: string;
  draftRaw: string;
  radiusRaw: string;
  radiusManual: boolean;
  excludeMooringId?: string;
  unit: DepthUnit;
};

function parsePositiveLoa(raw: string): number | null {
  const trimmed = raw.trim();
  if (trimmed === "") return null;
  const n = Number(trimmed);
  if (!Number.isFinite(n) || n <= 0 || n > MAX_TARGET_LOA_FT) return null;
  return n;
}

function parseDraftOverride(raw: string): number | null {
  const trimmed = raw.trim();
  if (trimmed === "") return null;
  const n = Number(trimmed);
  if (!Number.isFinite(n) || n < 0 || n > MAX_DRAFT_FT) return null;
  return n;
}

function swingRadiusFromLoaM(loaFt: number, allowanceM: number): number {
  return loaFt * FEET_TO_METERS + allowanceM;
}

function formatRadiusDisplay(meters: number, unit: DepthUnit): string {
  return String(Number(metersToUnit(meters, unit).toFixed(2)));
}

function isUnclaimedMooring(status: string, ownerUserId: string): boolean {
  return !ownerUserId && status !== "assigned";
}

function effectiveRadiusMeters(
  radiusRaw: string,
  loaRaw: string,
  unit: DepthUnit,
  allowanceM: number,
): number | null {
  const trimmedRadius = radiusRaw.trim();
  if (trimmedRadius !== "") {
    const n = Number(trimmedRadius);
    if (Number.isFinite(n) && n > 0) return unitToMeters(n, unit);
  }
  const loa = parsePositiveLoa(loaRaw);
  if (loa != null) return swingRadiusFromLoaM(loa, allowanceM);
  return null;
}

export default function AdminHarbor() {
  usePageTitle("Harbor settings");
  const tenant = useTenant();
  const brand = tenant?.theme.primaryColor ?? "#0f172a";
  const flash = useFlash();

  // The map, handed over by HarborMap once it has loaded (for the drawing controller and for
  // "save the current view as the start view").
  const { mapRef, ready: mapReady, onReady } = useEditorMap();
  const mooringOptsRef = useRef({ status: "available", physicalState: "unknown" as MooringPhysicalState, ownerUserId: "", reservedRadiusM: "", ratedCapacityFt: "", draftFt: "", measuredDepthM: "", shallowestSwingDepthM: "" });
  const newHarborNameRef = useRef("");

  // The admin read of /map (every mooring status): the server decides by the session.
  const { data, refetch: refetchMap } = useMapData();
  const [users, setUsers] = useState<PickerUser[]>([]);
  const [harbors, setHarbors] = useState<Harbor[]>([]);
  const [spatialView, setSpatialView] = useState<"active" | "archived">("active");
  const [archivedHarbors, setArchivedHarbors] = useState<Harbor[] | null>(null);
  const [archivedMoorings, setArchivedMoorings] = useState<MooringRecord[] | null>(null);
  const [archivedRestricted, setArchivedRestricted] = useState<Area[] | null>(null);
  const [archivedMooringFields, setArchivedMooringFields] = useState<Area[] | null>(null);
  const [restoreConflict, setRestoreConflict] = useState<(RestoreConflict & { kind: SpatialKind }) | null>(null);
  const [structures, setStructures] = useState<WaterfrontStructure[]>([]);
  const [showArchivedStructures, setShowArchivedStructures] = useState(false);
  const [archivedStructures, setArchivedStructures] = useState<WaterfrontStructure[]>([]);
  const [restoringStructureId, setRestoringStructureId] = useState<string | null>(null);
  const [patons, setPatons] = useState<Paton[]>([]);
  const [showArchivedPatons, setShowArchivedPatons] = useState(false);
  const [archivedPatons, setArchivedPatons] = useState<Paton[]>([]);
  const [restoringPatonId, setRestoringPatonId] = useState<string | null>(null);
  const [newHarborName, setNewHarborName] = useState("");
  const [active, setActive] = useState<Target>("mooring");
  // Persistent step-by-step mapping guidance shown while drawing/editing a boundary.
  // Stays inline (NOT flashed) so it remains visible while the HM maps.
  const [hint, setHint] = useState("");
  const [mooringOpts, setMooringOpts] = useState({ status: "available", physicalState: "unknown" as MooringPhysicalState, ownerUserId: "", reservedRadiusM: "", ratedCapacityFt: "", draftFt: "", measuredDepthM: "", shallowestSwingDepthM: "" });
  const newRadiusManualRef = useRef(false);
  const newMooringErrors = useFormErrors();
  const [latlng, setLatLng] = useState({ lat: "", lng: "" });
  const [patonForm, setPatonForm] = useState<PatonFormValues>(EMPTY_PATON_FORM);
  const patonFormRef = useRef<PatonFormValues>(EMPTY_PATON_FORM);
  patonFormRef.current = patonForm;
  const [patonLatLng, setPatonLatLng] = useState({ lat: "", lng: "" });
  const patonCreateErrors = useFormErrors();
  // Per-harbor rode/chain swing allowance (m), added to each boat's LOA to size its swing
  // circle. Held locally (seeded from /map once) so the input is controlled; sent on save.
  const [swingAllowance, setSwingAllowance] = useState("");
  const swingRef = useRef("");
  // Under-keel safety margin (m) added to a boat's draft for the too-shallow check.
  // Seeded from /map (default 0.5), sent on save like swingAllowance.
  const [keelClearance, setKeelClearance] = useState(""); // in the displayed depth unit
  const keelRef = useRef("");
  const [depthUnit, setDepthUnit] = useState<DepthUnit>("ft"); // per-municipality measurement unit, HM-set
  // Ref mirror so callbacks read the live unit without stale closures.
  const unitRef = useRef(depthUnit);
  unitRef.current = depthUnit;
  const settingsSeededRef = useRef(false);
  const [description, setDescription] = useState("");
  const descriptionRef = useRef("");
  const [season, setSeason] = useState("");
  const seasonRef = useRef("");
  const [vhfChannel, setVhfChannel] = useState("");
  const vhfChannelRef = useRef("");
  const [savingStartView, setSavingStartView] = useState(false);
  const dataRef = useRef(data);
  dataRef.current = data;
  const settingsErrors = useFormErrors();
  const setSettingsFieldErrorRef = useRef(settingsErrors.setFieldError);
  setSettingsFieldErrorRef.current = settingsErrors.setFieldError;
  // Current bathymetry survey (null = none), the upload form fields, and busy state.
  const [survey, setSurvey] = useState<DepthSurvey | null>(null);
  const [surveyFile, setSurveyFile] = useState<File | null>(null);
  const [surveyName, setSurveyName] = useState("");
  const [lowWaterOffsetM, setLowWaterOffsetM] = useState("");
  const [verticalDatum, setVerticalDatum] = useState("NAVD88");
  const [uploading, setUploading] = useState(false);
  // Current sonar imagery survey (null = none), its upload file, and busy state.
  const [sonar, setSonar] = useState<SonarSurvey | null>(null);
  const [sonarFile, setSonarFile] = useState<File | null>(null);
  const [sonarName, setSonarName] = useState("");
  const [sonarUploading, setSonarUploading] = useState(false);
  // The async sonar-ingest job in flight (null = none). Its windowed ingest runs in the
  // background; we poll its status for the progress display below.
  const [sonarJob, setSonarJob] = useState<IngestJob | null>(null);
  const sonarPollRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  // Current feature counts for the two GeoJSON survey display layers (null = none / not loaded).
  const [eelgrassCount, setEelgrassCount] = useState<number | null>(null);
  const [blockCount, setBlockCount] = useState<number | null>(null);
  // Archived surveys & display layers.
  const [showSurveyArchive, setShowSurveyArchive] = useState(false);
  const [archivedDepthSurveys, setArchivedDepthSurveys] = useState<DepthSurvey[]>([]);
  const [archivedSonarSurveys, setArchivedSonarSurveys] = useState<SonarSurvey[]>([]);
  const [archivedSurveyLayers, setArchivedSurveyLayers] = useState<ArchivedSurveyLayer[]>([]);
  const [restoringSurveyKey, setRestoringSurveyKey] = useState<string | null>(null);
  // Name for the next drawn feature. null = use the auto-suggested default (next
  // number); a string = the admin's override. Reset after each save / target switch.
  const [drawNameOverride, setDrawNameOverride] = useState<string | null>(null);
  const effectiveDrawNameRef = useRef("");

  // The harbor list (names + boundaries for the side panel). The map data itself comes from
  // useMapData, which every map on the page shares.
  const loadHarbors = useCallback(async () => {
    const { data: hs } = await api.GET("/admin/harbors");
    setHarbors((hs as Harbor[]) ?? []);
  }, []);
  const loadArchivedSpatial = useCallback(async () => {
    const [hs, ms, rs, fs] = await Promise.all([
      api.GET("/admin/harbors", { params: { query: { archived: true } } }),
      api.GET("/admin/moorings", { params: { query: { archived: true } } }),
      api.GET("/admin/restricted-areas", { params: { query: { archived: true } } }),
      api.GET("/admin/mooring-fields", { params: { query: { archived: true } } }),
    ]);
    if (!hs.response.ok || !ms.response.ok || !rs.response.ok || !fs.response.ok) {
      flash.error("Couldn't load archived harbor items.");
    }
    setArchivedHarbors((hs.data as Harbor[] | undefined) ?? []);
    setArchivedMoorings((ms.data as MooringRecord[] | undefined) ?? []);
    setArchivedRestricted((rs.data as Area[] | undefined) ?? []);
    setArchivedMooringFields((fs.data as Area[] | undefined) ?? []);
  }, [flash]);
  const loadStructures = useCallback(async () => {
    const { data: sts, response } = await api.GET("/admin/structures");
    if (response.ok && Array.isArray(sts)) setStructures(sts);
  }, []);
  const loadArchivedStructures = useCallback(async () => {
    const { data: sts, response } = await api.GET("/admin/structures", { params: { query: { archived: true } } });
    if (response.ok && Array.isArray(sts)) setArchivedStructures(sts);
  }, []);
  const loadPatons = useCallback(async () => {
    const { data: ps, response } = await api.GET("/admin/patons");
    if (response.ok && Array.isArray(ps)) setPatons(ps);
  }, []);
  const loadArchivedPatons = useCallback(async () => {
    const { data: ps, response } = await api.GET("/admin/patons", { params: { query: { archived: true } } });
    if (response.ok && Array.isArray(ps)) setArchivedPatons(ps);
  }, []);
  const loadSurveyArchive = useCallback(async () => {
    const [dRes, sRes, lRes] = await Promise.all([
      api.GET("/admin/depth-survey/archived"),
      api.GET("/admin/sonar-survey/archived"),
      api.GET("/admin/survey-layers/archived"),
    ]);
    if (dRes.response.ok && Array.isArray(dRes.data)) setArchivedDepthSurveys(dRes.data);
    if (sRes.response.ok && Array.isArray(sRes.data)) setArchivedSonarSurveys(sRes.data);
    if (lRes.response.ok && Array.isArray(lRes.data)) setArchivedSurveyLayers(lRes.data);
  }, []);
  const refetch = useCallback(async () => {
    await Promise.all([refetchMap(), loadHarbors(), loadStructures(), loadPatons()]);
  }, [refetchMap, loadHarbors, loadStructures, loadPatons]);

  // Seed harbor settings once from /map so subsequent refetches do not overwrite in-progress edits.
  useEffect(() => {
    if (!data || settingsSeededRef.current) return;
    settingsSeededRef.current = true;
    const u = depthUnitOf(data.settings.depthUnit);
    const sw = String(Number(metersToUnit(data.settings.mooringSwingAllowanceM ?? 5, u).toFixed(2)));
    const kl = String(Number(metersToUnit(data.settings.depthSafetyMarginM ?? 0.5, u).toFixed(2)));
    setDepthUnit(u);
    unitRef.current = u;
    setSwingAllowance(sw);
    swingRef.current = sw;
    setKeelClearance(kl);
    keelRef.current = kl;
    const desc = data.settings.description ?? "";
    const sea = data.settings.season ?? "";
    const vhf = data.settings.vhfChannel ?? "";
    setDescription(desc);
    descriptionRef.current = desc;
    setSeason(sea);
    seasonRef.current = sea;
    setVhfChannel(vhf);
    vhfChannelRef.current = vhf;
  }, [data]);

  // Load the current bathymetry survey on mount (404 = none).
  const loadSurvey = useCallback(async () => {
    const { data, response } = await api.GET("/admin/depth-survey");
    setSurvey(response.status === 200 ? ((data as DepthSurvey) ?? null) : null);
  }, []);
  useEffect(() => {
    void loadSurvey();
  }, [loadSurvey]);

  // Load the current sonar imagery survey on mount (404 = none).
  const loadSonar = useCallback(async () => {
    const { data, response } = await api.GET("/admin/sonar-survey");
    setSonar(response.status === 200 ? ((data as SonarSurvey) ?? null) : null);
  }, []);

  // Poll the async sonar-ingest job: while pending/running, refresh progress every 2s; on a
  // terminal status, stop and reload the (now-swapped-in) survey + map. Self-scheduling via
  // sonarPollRef so it survives re-renders and is cancellable on unmount. `announce` flashes the
  // terminal outcome; it is false on the FIRST look (the mount resume, where the latest job may
  // be an old, already-finished one) and true for every subsequent scheduled poll — so a job we
  // actually watch run to completion is announced, but a stale finished one on load is not.
  const pollSonarJob = useCallback(async (announce: boolean) => {
    const { data, response } = await api.GET("/admin/sonar-survey/job");
    if (response.status !== 200 || !data) {
      setSonarJob(null);
      return;
    }
    const job = data as IngestJob;
    const active = job.status === "pending" || job.status === "running";
    setSonarJob(active ? job : null);
    if (active) {
      sonarPollRef.current = setTimeout(() => void pollSonarJob(true), 2000);
      return;
    }
    if (!announce) return;
    if (job.status === "succeeded") {
      flash.success("Sonar imagery ingested.");
      await loadSonar();
      await refetch();
    } else {
      flash.error(job.error ? `Sonar ingest failed: ${job.error}` : "Sonar ingest failed.");
    }
  }, [flash, loadSonar, refetch]);

  useEffect(() => {
    void loadSonar();
    // Resume the progress display if an ingest is mid-flight at load (don't announce a stale one).
    void pollSonarJob(false);
    return () => {
      if (sonarPollRef.current) clearTimeout(sonarPollRef.current);
    };
  }, [loadSonar, pollSonarJob]);

  useEffect(() => {
    mooringOptsRef.current = mooringOpts;
  }, [mooringOpts]);
  useEffect(() => {
    newHarborNameRef.current = newHarborName;
  }, [newHarborName]);

  // Load picker users + initial map data.
  useEffect(() => {
    void api.GET("/admin/harbor/users").then(({ data }) => setUsers((data as PickerUser[]) ?? []));
    void loadHarbors();
    void loadStructures();
    void loadPatons();
  }, [loadHarbors, loadStructures, loadPatons]);

  const [mooringEdit, setMooringEdit] = useState({
    status: "available",
    physicalState: "unknown" as MooringPhysicalState,
    ownerUserId: "",
    reservedRadiusM: "",
    ratedCapacityFt: "",
    draftFt: "",
    measuredDepthM: "",
    shallowestSwingDepthM: "",
    label: "",
  });
  const mooringEditRef = useRef(mooringEdit);
  mooringEditRef.current = mooringEdit;
  const editOriginalFlagsRef = useRef({ hadRatedCapacity: false, hadReservedRadius: false, hadMeasuredDepth: false, hadShallowestSwingDepth: false });
  const editRadiusManualRef = useRef(false);
  const [liveEditPoint, setLiveEditPoint] = useState<[number, number] | null>(null);
  const [liveValidation, setLiveValidation] = useState<MooringValidationPreview | null>(null);
  const [newValidation, setNewValidation] = useState<MooringValidationPreview | null>(null);
  const editValidateSeqRef = useRef(0);
  const newValidateSeqRef = useRef(0);
  const editThrottledValidateRef = useRef<Throttled<[ValidateCandidateArgs]> | null>(null);
  const newThrottledValidateRef = useRef<Throttled<[ValidateCandidateArgs]> | null>(null);
  const [patonEdit, setPatonEdit] = useState<PatonFormValues>(EMPTY_PATON_FORM);
  const patonEditRef = useRef<PatonFormValues>(EMPTY_PATON_FORM);
  patonEditRef.current = patonEdit;
  // The name and waitlist status being edited for a mooring field (and name for harbor /
  // restricted area). Saved together with the geometry by the edit autosave pipeline.
  const [editName, setEditName] = useState("");
  const editNameRef = useRef(editName);
  editNameRef.current = editName;
  const [editFieldWaitlistOpen, setEditFieldWaitlistOpen] = useState(false);
  const editFieldWaitlistOpenRef = useRef(editFieldWaitlistOpen);
  editFieldWaitlistOpenRef.current = editFieldWaitlistOpen;
  const [newFieldWaitlistOpen, setNewFieldWaitlistOpen] = useState(false);
  const newFieldWaitlistOpenRef = useRef(newFieldWaitlistOpen);
  newFieldWaitlistOpenRef.current = newFieldWaitlistOpen;
  const activeEditRef = useRef<{ kind: Target; id: string; geom: Geometry } | null>(null);
  const editGeomInvalidRef = useRef(false);
  const editErrors = useFormErrors();
  // The pinned "Editing …" panel lives at the top of the sidebar; "edit" can be clicked
  // from a list far down the scroll, so bring the panel into view when an edit begins.
  const editPanelRef = useRef<HTMLDivElement | null>(null);

  const validateNonNegNumber = useCallback((raw: string, allowEmpty: boolean): boolean => {
    const trimmed = raw.trim();
    if (trimmed === "") return allowEmpty;
    const n = Number(trimmed);
    return !Number.isNaN(n) && Number.isFinite(n) && n >= 0;
  }, []);

  const runMooringValidate = useCallback(async (args: ValidateCandidateArgs, scope: "edit" | "new") => {
    const seqRef = scope === "edit" ? editValidateSeqRef : newValidateSeqRef;
    const seq = ++seqRef.current;
    const body: components["schemas"]["ValidateRequest"] = {
      point: geo({ type: "Point", coordinates: [args.lng, args.lat] }),
    };
    const loa = parsePositiveLoa(args.loaRaw);
    if (loa != null) body.vesselLoaFt = loa;
    const draft = parseDraftOverride(args.draftRaw);
    if (draft != null) body.draftFt = draft;
    const trimmedRadius = args.radiusRaw.trim();
    if (trimmedRadius !== "") {
      const n = Number(trimmedRadius);
      if (Number.isFinite(n) && n > 0 && (args.radiusManual || loa == null)) {
        body.radiusM = unitToMeters(n, args.unit);
      }
    }
    if (args.excludeMooringId) {
      body.excludeMooringId = args.excludeMooringId;
    }
    try {
      const { data: vdata, response } = await api.POST("/moorings/validate", { body });
      if (seq !== seqRef.current) return;
      if (!response.ok || !vdata) return;
      const result: MooringValidationPreview = {
        valid: vdata.valid,
        reasons: vdata.reasons ?? [],
        message: vdata.message ?? undefined,
        radiusM: vdata.radiusM ?? undefined,
        minDepthM: vdata.minDepthM ?? null,
      };
      if (scope === "edit") setLiveValidation(result);
      else setNewValidation(result);
    } catch {
      // Ignore transient validation errors during drag.
    }
  }, []);

  useEffect(() => {
    const editThrottled = trailingThrottle((args: ValidateCandidateArgs) => {
      void runMooringValidate(args, "edit");
    }, 120);
    const newThrottled = trailingThrottle((args: ValidateCandidateArgs) => {
      void runMooringValidate(args, "new");
    }, 120);
    editThrottledValidateRef.current = editThrottled;
    newThrottledValidateRef.current = newThrottled;
    return () => {
      editThrottled.cancel();
      newThrottled.cancel();
      editThrottledValidateRef.current = null;
      newThrottledValidateRef.current = null;
    };
  }, [runMooringValidate]);

  const cancelNewValidation = useCallback(() => {
    newThrottledValidateRef.current?.cancel();
    newValidateSeqRef.current++;
    setNewValidation(null);
  }, []);

  const cancelEditValidation = useCallback(() => {
    editThrottledValidateRef.current?.cancel();
    editValidateSeqRef.current++;
    setLiveValidation(null);
  }, []);

  const validateEdit = useCallback((): boolean => {
    const activeTarget = activeEditRef.current;
    if (!activeTarget) return true;
    if (editGeomInvalidRef.current) return false;
    if (activeTarget.kind === "mooring") {
      const m = mooringEditRef.current;
      if (!validateNonNegNumber(m.reservedRadiusM, true)) {
        return false;
      }
      if (isUnclaimedMooring(m.status, m.ownerUserId)) {
        const capRaw = m.ratedCapacityFt.trim();
        if (capRaw !== "" && parsePositiveLoa(capRaw) === null) {
          return false;
        }
        const draftRaw = m.draftFt.trim();
        if (draftRaw !== "" && parseDraftOverride(draftRaw) === null) {
          return false;
        }
      }
    }
    if (activeTarget.kind === "paton" && !patonEditRef.current.aidName.trim()) {
      editErrors.setFieldError("aidName", "Enter an aid name.");
      return false;
    }
    return true;
  }, [validateNonNegNumber, editErrors]);

  const saveEditFeature = useCallback(async () => {
    const activeTarget = activeEditRef.current;
    if (!activeTarget) return { ok: true };
    const { kind, id, geom } = activeTarget;
    let res: { response: Response; error?: unknown };
    if (kind === "harbor") {
      res = await api.PUT("/admin/harbors/{id}", {
        params: { path: { id } },
        body: { geom: geo(geom), name: editNameRef.current.trim() || undefined } as never,
      });
    } else if (kind === "restricted") {
      res = await api.PUT("/admin/restricted-areas/{id}", {
        params: { path: { id } },
        body: { geom: geo(geom), name: editNameRef.current.trim() || undefined } as never,
      });
    } else if (kind === "mooring-field") {
      res = await api.PUT("/admin/mooring-fields/{id}", {
        params: { path: { id } },
        body: {
          geom: geo(geom),
          name: editNameRef.current.trim() || undefined,
          waitlistOpen: editFieldWaitlistOpenRef.current,
        } as never,
      });
    } else if (kind === "paton") {
      res = await api.PUT("/admin/patons/{id}", {
        params: { path: { id } },
        body: {
          ...patonEditRef.current,
          permittedPoint: geo(geom),
        },
      });
    } else {
      const m = mooringEditRef.current;
      const unclaimed = isUnclaimedMooring(m.status, m.ownerUserId);
      const trimmedRadius = m.reservedRadiusM.trim();
      const trimmedCap = m.ratedCapacityFt.trim();
      const trimmedMeasured = m.measuredDepthM.trim();
      const trimmedSwing = m.shallowestSwingDepthM.trim();
      const manualDepthAllowed = !dataRef.current?.settings.hasDepthSurvey || liveValidation?.minDepthM == null;
      const body: Record<string, unknown> = {
        geom: geo(geom),
        physicalState: m.physicalState,
        ownerUserId: m.ownerUserId || undefined,
        label: m.label || undefined,
      };
      if (trimmedRadius) {
        body.reservedRadiusM = unitToMeters(Number(trimmedRadius), unitRef.current);
      } else if (editOriginalFlagsRef.current.hadReservedRadius) {
        body.clearReservedRadiusM = true;
      }
      if (unclaimed) {
        if (trimmedCap) {
          body.ratedCapacityFt = Number(trimmedCap);
        } else if (editOriginalFlagsRef.current.hadRatedCapacity) {
          body.clearRatedCapacityFt = true;
        }
      }
      if (manualDepthAllowed) {
        if (trimmedMeasured) {
          body.measuredDepthM = unitToMeters(Number(trimmedMeasured), unitRef.current);
        } else if (editOriginalFlagsRef.current.hadMeasuredDepth) {
          body.clearMeasuredDepthM = true;
        }
        if (trimmedSwing) {
          body.shallowestSwingDepthM = unitToMeters(Number(trimmedSwing), unitRef.current);
        } else if (editOriginalFlagsRef.current.hadShallowestSwingDepth) {
          body.clearShallowestSwingDepthM = true;
        }
      }
      res = await api.PUT("/admin/moorings/{id}", {
        params: { path: { id } },
        body: body as never,
      });
      if (res.response.ok) {
        editOriginalFlagsRef.current = {
          hadRatedCapacity: unclaimed ? Boolean(trimmedCap) : editOriginalFlagsRef.current.hadRatedCapacity,
          hadReservedRadius: Boolean(trimmedRadius),
          hadMeasuredDepth: manualDepthAllowed ? Boolean(trimmedMeasured) : editOriginalFlagsRef.current.hadMeasuredDepth,
          hadShallowestSwingDepth: manualDepthAllowed ? Boolean(trimmedSwing) : editOriginalFlagsRef.current.hadShallowestSwingDepth,
        };
      }
    }
    if (!res.response.ok) {
      const msg = serverMessage(res.error) ?? "Could not save changes.";
      const field = serverField(res.error);
      if (field) {
        editErrors.setFieldError(field, msg);
        if (field === "physicalState") return { ok: false, error: "Could not save changes." };
      }
      return { ok: false, error: msg };
    }
    editErrors.clearAll();
    await refetch();
    return { ok: true };
  }, [refetch, editErrors]);

  const editAutosave = useAutosave({
    save: saveEditFeature,
    validate: validateEdit,
  });

  const handleMapUpdate = useCallback(
    async (kind: Target, id: string, geom: Geometry) => {
      activeEditRef.current = { kind, id, geom };
      editGeomInvalidRef.current = false;
      editErrors.clearField("coords");
      if (kind === "mooring" && geom.type === "Point") {
        const coords = geom.coordinates as [number, number];
        setLiveEditPoint([coords[0], coords[1]]);
        editThrottledValidateRef.current?.cancel();
        const m = mooringEditRef.current;
        if (isUnclaimedMooring(m.status, m.ownerUserId) && (parsePositiveLoa(m.ratedCapacityFt) != null || m.reservedRadiusM.trim() !== "")) {
          void runMooringValidate(
            {
              lng: coords[0],
              lat: coords[1],
              loaRaw: m.ratedCapacityFt,
              draftRaw: m.draftFt,
              radiusRaw: m.reservedRadiusM,
              radiusManual: editRadiusManualRef.current,
              excludeMooringId: id,
              unit: unitRef.current,
            },
            "edit",
          );
        } else {
          cancelEditValidation();
        }
      }
      await editAutosave.saveNow();
    },
    [editAutosave, editErrors, runMooringValidate, cancelEditValidation],
  );

  const handleMooringDragChange = useCallback((id: string, geom: Geometry) => {
    if (geom.type !== "Point") return;
    if (activeEditRef.current && activeEditRef.current.kind === "mooring" && activeEditRef.current.id === id) {
      activeEditRef.current.geom = geom;
    }
    const coords = geom.coordinates as [number, number];
    setLiveEditPoint([coords[0], coords[1]]);
    const m = mooringEditRef.current;
    if (!isUnclaimedMooring(m.status, m.ownerUserId) || (parsePositiveLoa(m.ratedCapacityFt) === null && m.reservedRadiusM.trim() === "")) {
      cancelEditValidation();
      return;
    }
    editThrottledValidateRef.current?.({
      lng: coords[0],
      lat: coords[1],
      loaRaw: m.ratedCapacityFt,
      draftRaw: m.draftFt,
      radiusRaw: m.reservedRadiusM,
      radiusManual: editRadiusManualRef.current,
      excludeMooringId: id,
      unit: unitRef.current,
    });
  }, [cancelEditValidation]);

  const createHarbor = useCallback(async (geom: Geometry) => {
    const name = newHarborNameRef.current.trim() || "Harbor";
    await api.POST("/admin/harbors", { body: { name, geom: geo(geom) } as never });
    setNewHarborName("");
    flash.success("Saved harbor.");
    await refetch();
  }, [flash, refetch]);

  // One mooring-create path, reused by the mooring `onCreate` (draw-finish) AND the
  // lat/lng "Add" button (DRY — replaces today's saveGeom-direct call).
  const createMooringAt = useCallback(async (geom: Geometry): Promise<boolean> => {
    const o = mooringOptsRef.current;
    const unclaimed = isUnclaimedMooring(o.status, o.ownerUserId);
    const capTrim = o.ratedCapacityFt.trim();
    const radTrim = o.reservedRadiusM.trim();
    const measuredTrim = o.measuredDepthM.trim();
    const swingTrim = o.shallowestSwingDepthM.trim();
    if (unclaimed && capTrim !== "" && parsePositiveLoa(capTrim) === null) {
      newMooringErrors.setFieldError("ratedCapacityFt", "Enter a boat length greater than 0 and at most 1000 ft.");
      return false;
    }
    if (!validateNonNegNumber(radTrim, true)) {
      newMooringErrors.setFieldError("reservedRadius", "Enter a number that is 0 or more.");
      return false;
    }
    if (!validateNonNegNumber(measuredTrim, true)) {
      newMooringErrors.setFieldError("measuredDepthM", "Enter a number that is 0 or more.");
      return false;
    }
    if (!validateNonNegNumber(swingTrim, true)) {
      newMooringErrors.setFieldError("shallowestSwingDepthM", "Enter a number that is 0 or more.");
      return false;
    }
    const allowanceM = dataRef.current?.settings.mooringSwingAllowanceM ?? 5;
    const loa = unclaimed ? parsePositiveLoa(capTrim) : null;
    const radiusMeters = radTrim !== ""
      ? unitToMeters(Number(radTrim), unitRef.current)
      : loa != null
        ? swingRadiusFromLoaM(loa, allowanceM)
        : undefined;
    const manualDepthAllowed = !dataRef.current?.settings.hasDepthSurvey || newValidation?.minDepthM == null;
    const res = await api.POST("/admin/moorings", {
      body: {
        geom: geo(geom),
        status: o.status,
        physicalState: o.physicalState,
        ownerUserId: o.ownerUserId || undefined,
        reservedRadiusM: radiusMeters,
        ratedCapacityFt: loa ?? undefined,
        measuredDepthM: manualDepthAllowed && measuredTrim !== "" ? unitToMeters(Number(measuredTrim), unitRef.current) : undefined,
        shallowestSwingDepthM: manualDepthAllowed && swingTrim !== "" ? unitToMeters(Number(swingTrim), unitRef.current) : undefined,
        label: effectiveDrawNameRef.current,
      } as never,
    });
    if (!res.response.ok) {
      const msg = serverMessage(res.error) ?? "Could not save mooring.";
      const field = serverField(res.error);
      if (field) newMooringErrors.setFieldError(field, msg);
      flash.error(msg);
      return false;
    }
    setDrawNameOverride(null);
    newMooringErrors.clearAll();
    flash.success("Saved mooring.");
    await refetch();
    return true;
  }, [flash, refetch, newMooringErrors, validateNonNegNumber]);

  const createPatonAt = useCallback(async (geom: Geometry) => {
    patonCreateErrors.clearAll();
    const res = await api.POST("/admin/patons", {
      body: {
        ...patonFormRef.current,
        permittedPoint: geo(geom),
      },
    });
    if (!res.response.ok) {
      const msg = serverMessage(res.error) ?? "Could not save PATON.";
      const field = serverField(res.error);
      if (field) patonCreateErrors.setFieldError(field, msg);
      flash.error(msg);
      return;
    }
    setPatonForm(EMPTY_PATON_FORM);
    patonFormRef.current = EMPTY_PATON_FORM;
    setPatonLatLng({ lat: "", lng: "" });
    flash.success("Saved PATON.");
    await refetch();
  }, [flash, refetch, patonCreateErrors]);

  const editor = useMapEditor({
    mapRef,
    ready: mapReady,
    brand,
    features: {
      harbor: {
        kind: "harbor", geometry: "polygon",
        onCreate: createHarbor,
        onUpdate: (id, geom) => handleMapUpdate("harbor", id, geom),
      },
      restricted: {
        kind: "restricted", geometry: "polygon",
        onCreate: async (geom) => { await api.POST("/admin/restricted-areas", { body: { geom: geo(geom), name: effectiveDrawNameRef.current } as never }); setDrawNameOverride(null); flash.success("Saved restricted area."); await refetch(); },
        onUpdate: (id, geom) => handleMapUpdate("restricted", id, geom),
      },
      "mooring-field": {
        kind: "mooring-field", geometry: "polygon",
        onCreate: async (geom) => {
          await api.POST("/admin/mooring-fields", {
            body: {
              geom: geo(geom),
              name: effectiveDrawNameRef.current,
              waitlistOpen: newFieldWaitlistOpenRef.current,
            } as never,
          });
          setDrawNameOverride(null);
          setNewFieldWaitlistOpen(false);
          newFieldWaitlistOpenRef.current = false;
          flash.success("Saved mooring field.");
          await refetch();
        },
        onUpdate: (id, geom) => handleMapUpdate("mooring-field", id, geom),
      },
      mooring: {
        kind: "mooring", geometry: "point",
        onCreate: async (geom) => { await createMooringAt(geom); },
        onUpdate: (id, geom) => handleMapUpdate("mooring", id, geom),
        onChange: handleMooringDragChange,
      },
      paton: {
        kind: "paton", geometry: "point",
        onCreate: createPatonAt,
        onUpdate: (id, geom) => handleMapUpdate("paton", id, geom),
      },
    },
  });

  // Bring the pinned edit panel into view whenever an edit begins (it sits at the top of
  // the sidebar, but "edit" may be clicked from a list lower in the scroll).
  const editTarget = editor.target;
  useEffect(() => {
    if (editTarget) editPanelRef.current?.scrollIntoView({ behavior: "smooth", block: "nearest" });
  }, [editTarget]);



  function chooseTarget(t: Target) {
    editor.startDraw(t);
    setActive(t);
    setDrawNameOverride(null); // show the fresh suggested default for the new target
    if (t !== "mooring") cancelNewValidation();
  }

  async function addMooringByLatLng() {
    const lat = Number(latlng.lat);
    const lng = Number(latlng.lng);
    if (
      !latlng.lat.trim() ||
      !latlng.lng.trim() ||
      !Number.isFinite(lat) ||
      !Number.isFinite(lng) ||
      lat < -90 ||
      lat > 90 ||
      lng < -180 ||
      lng > 180
    ) {
      flash.error("Enter valid lat/lng.");
      return;
    }
    const ok = await createMooringAt({ type: "Point", coordinates: [lng, lat] });
    if (ok) {
      setLatLng({ lat: "", lng: "" });
      cancelNewValidation();
    }
  }

  async function addPatonByLatLng() {
    patonCreateErrors.clearAll();
    const lat = Number(patonLatLng.lat);
    const lng = Number(patonLatLng.lng);
    if (
      !patonLatLng.lat.trim() ||
      !patonLatLng.lng.trim() ||
      !Number.isFinite(lat) ||
      !Number.isFinite(lng) ||
      lat < -90 ||
      lat > 90 ||
      lng < -180 ||
      lng > 180
    ) {
      patonCreateErrors.setFieldError("permittedPoint", "Enter valid latitude and longitude coordinates.");
      return;
    }
    await createPatonAt({ type: "Point", coordinates: [lng, lat] });
  }

  async function deletePaton(id: string) {
    await api.DELETE("/admin/patons/{id}", { params: { path: { id } } });
    flash.success("Deleted PATON.");
    await refetch();
    if (showArchivedPatons) await loadArchivedPatons();
  }

  async function restorePaton(id: string) {
    setRestoringPatonId(id);
    try {
      const { response } = await api.POST("/admin/patons/{id}/restore", { params: { path: { id } } });
      if (!response.ok) {
        flash.error("Could not restore PATON.");
        return;
      }
      flash.success("Restored PATON.");
      await Promise.all([refetch(), loadArchivedPatons()]);
    } finally {
      setRestoringPatonId(null);
    }
  }

  async function deleteStructure(id: string) {
    const { response } = await api.DELETE("/admin/structures/{id}", { params: { path: { id } } });
    if (!response.ok) {
      flash.error("Could not delete structure.");
      return;
    }
    flash.success("Deleted structure.");
    await refetch();
    if (showArchivedStructures) await loadArchivedStructures();
  }

  async function restoreStructure(id: string) {
    setRestoringStructureId(id);
    try {
      const { response } = await api.POST("/admin/structures/{id}/restore", { params: { path: { id } } });
      if (!response.ok) {
        flash.error("Could not restore structure.");
        return;
      }
      flash.success("Restored structure.");
      await Promise.all([refetch(), loadArchivedStructures()]);
    } finally {
      setRestoringStructureId(null);
    }
  }

  async function del(kind: "restricted-areas" | "mooring-fields" | "moorings", id: string) {
    const deleteDispatch: Record<typeof kind, (id: string) => Promise<{ response: Response; error?: unknown }>> = {
      "restricted-areas": (id) => api.DELETE("/admin/restricted-areas/{id}", { params: { path: { id } } }),
      "mooring-fields":   (id) => api.DELETE("/admin/mooring-fields/{id}",   { params: { path: { id } } }),
      "moorings":         (id) => api.DELETE("/admin/moorings/{id}",          { params: { path: { id } } }),
    };
    const res = await deleteDispatch[kind](id);
    if (!res.response.ok) {
      flash.error(serverMessage(res.error) ?? "Couldn't archive that item.");
      return;
    }
    if (activeEditRef.current?.id === id) exitEdit();
    await refetch();
    if (spatialView === "archived") await loadArchivedSpatial();
  }

  async function deleteHarbor(id: string) {
    const res = await api.DELETE("/admin/harbors/{id}", { params: { path: { id } } });
    if (!res.response.ok) {
      flash.error(serverMessage(res.error) ?? "Couldn't archive that harbor.");
      return;
    }
    if (activeEditRef.current?.id === id) exitEdit();
    await refetch();
    if (spatialView === "archived") await loadArchivedSpatial();
  }

  async function restoreSpatialItem(
    kind: SpatialKind,
    id: string,
    currentValue: string,
    newValue?: string,
  ): Promise<{ ok: true } | { ok: false; message: string }> {
    let res: { response: Response; data?: unknown; error?: unknown };
    if (kind === "harbor") {
      res = await api.POST("/admin/harbors/{id}/restore", {
        params: { path: { id } },
        body: newValue !== undefined ? { name: newValue } : undefined,
      });
    } else if (kind === "restricted") {
      res = await api.POST("/admin/restricted-areas/{id}/restore", {
        params: { path: { id } },
        body: newValue !== undefined ? { name: newValue } : undefined,
      });
    } else if (kind === "mooring-field") {
      res = await api.POST("/admin/mooring-fields/{id}/restore", {
        params: { path: { id } },
        body: newValue !== undefined ? { name: newValue } : undefined,
      });
    } else {
      res = await api.POST("/admin/moorings/{id}/restore", {
        params: { path: { id } },
        body: newValue !== undefined ? { label: newValue } : undefined,
      });
    }

    if (res.response.ok && res.data) {
      const d = res.data as { name?: string; label?: string };
      const labelText = kind === "mooring" ? d.label || "Mooring" : d.name || "Item";
      const kindLabel =
        kind === "harbor"
          ? "Harbor"
          : kind === "restricted"
            ? "Restricted area"
            : kind === "mooring-field"
              ? "Mooring field"
              : "Mooring";
      flash.success(`${kindLabel} ${labelText} restored.`);
      await Promise.all([refetch(), loadArchivedSpatial()]);
      return { ok: true };
    }

    const msg = serverMessage(res.error) ?? "Couldn't restore that item.";
    const expectedField = kind === "mooring" ? "label" : "name";
    if (newValue === undefined && res.response.status === 400 && serverField(res.error) === expectedField) {
      setRestoreConflict({ kind, id, currentValue, message: msg });
      return { ok: false, message: msg };
    }
    if (newValue === undefined) {
      flash.error(msg);
    }
    return { ok: false, message: msg };
  }
  function startNewHarbor() {
    editor.startDraw("harbor");
    setActive("harbor");
    cancelNewValidation();
    setHint(`Draw the boundary for "${newHarborName.trim() || "new harbor"}" (click vertices, double-click to finish).`);
  }
  function resetEditSession() {
    cancelEditValidation();
    setLiveEditPoint(null);
    editAutosave.reset();
    editErrors.clearAll();
    editGeomInvalidRef.current = false;
  }

  // startEdit loads a harbor's boundary into Terra Draw's select/edit mode (drag the
  // shape, drag/add/delete vertices) and seeds the edit panel's Name field.
  function startEdit(h: Harbor) {
    resetEditSession();
    const geom = h.geom as Geometry;
    activeEditRef.current = { kind: "harbor", id: h.id, geom };
    editor.startEdit("harbor", h.id, geom);
    setActive("harbor");
    setEditName(h.name);
    editNameRef.current = h.name;
    setHint("");
  }

  // startEditFeature loads an existing polygon feature (restricted area / mooring field)
  // into the shared editor's select/edit mode, reusing the same flow as harbor editing.
  function startEditFeature(kind: "restricted" | "mooring-field", f: Feat, name: string) {
    const id = String(f.properties?.id ?? "");
    if (!id || !f.geometry) return;
    resetEditSession();
    const geom = f.geometry as Geometry;
    activeEditRef.current = { kind, id, geom };
    editor.startEdit(kind, id, geom);
    setActive(kind as Target);
    setEditName(name);
    editNameRef.current = name;
    if (kind === "mooring-field") {
      const open = Boolean(f.properties?.waitlistOpen);
      setEditFieldWaitlistOpen(open);
      editFieldWaitlistOpenRef.current = open;
    }
    setHint("");
  }

  // startEditMooring loads a mooring as a draggable point in the shared editor's select
  // mode and seeds the mooring-edit form with the mooring's current properties, so the
  // dragged point + the form fields save together via the edit autosave pipeline.
  function startEditMooring(id: string) {
    const f = moorings.find((x) => String(x.properties?.id) === id);
    if (!f || !f.geometry) return;
    resetEditSession();
    const p = f.properties ?? {};
    const allowanceM = dataRef.current?.settings.mooringSwingAllowanceM ?? 5;
    const capNum = p.ratedCapacityFt != null ? Number(p.ratedCapacityFt) : null;
    const radNum = p.reservedRadiusM != null ? Number(p.reservedRadiusM) : null;
    const measuredNum = p.measuredDepthM != null ? Number(p.measuredDepthM) : null;
    const swingNum = p.shallowestSwingDepthM != null ? Number(p.shallowestSwingDepthM) : null;
    editOriginalFlagsRef.current = {
      hadRatedCapacity: capNum !== null,
      hadReservedRadius: radNum !== null,
      hadMeasuredDepth: measuredNum !== null,
      hadShallowestSwingDepth: swingNum !== null,
    };
    editRadiusManualRef.current =
      radNum !== null &&
      (capNum === null || Math.abs(radNum - swingRadiusFromLoaM(capNum, allowanceM)) > 0.05);
    const rawPhysical = typeof p.physicalState === "string" && p.physicalState in MOORING_PHYSICAL_STATE_LABELS
      ? (p.physicalState as MooringPhysicalState)
      : "unknown";
    const next = {
      status: String(p.tenure ?? p.status ?? "available"),
      physicalState: rawPhysical,
      ownerUserId: String(p.ownerUserId ?? ""),
      reservedRadiusM: radNum != null ? formatRadiusDisplay(radNum, unitRef.current) : "",
      ratedCapacityFt: capNum != null ? String(Number(capNum)) : "",
      draftFt: "",
      measuredDepthM: measuredNum != null ? formatRadiusDisplay(measuredNum, unitRef.current) : "",
      shallowestSwingDepthM: swingNum != null ? formatRadiusDisplay(swingNum, unitRef.current) : "",
      label: String(p.label ?? ""),
    };
    const geom = f.geometry as Geometry;
    activeEditRef.current = { kind: "mooring", id, geom };
    setMooringEdit(next);
    mooringEditRef.current = next;
    editor.startEdit("mooring", id, geom);
    setActive("mooring");
    setHint("");
    if (geom.type === "Point") {
      const coords = geom.coordinates as [number, number];
      setLiveEditPoint([coords[0], coords[1]]);
      if (isUnclaimedMooring(next.status, next.ownerUserId) && (parsePositiveLoa(next.ratedCapacityFt) != null || next.reservedRadiusM.trim() !== "")) {
        void runMooringValidate(
          {
            lng: coords[0],
            lat: coords[1],
            loaRaw: next.ratedCapacityFt,
            draftRaw: next.draftFt,
            radiusRaw: next.reservedRadiusM,
            radiusManual: editRadiusManualRef.current,
            excludeMooringId: id,
            unit: unitRef.current,
          },
          "edit",
        );
      }
    }
  }

  function startEditPaton(p: Paton) {
    resetEditSession();
    const next = patonToFormValues(p);
    const geom: Geometry = { type: "Point", coordinates: [p.permittedLng, p.permittedLat] };
    activeEditRef.current = { kind: "paton", id: p.id, geom };
    setPatonEdit(next);
    patonEditRef.current = next;
    editor.startEdit("paton", p.id, geom);
    setActive("paton");
    setHint("");
  }

  function exitEdit() {
    resetEditSession();
    activeEditRef.current = null;
    editor.exitEdit();
    setActive("mooring");
    setEditName("");
    editNameRef.current = "";
    setHint(""); // the editing instruction no longer applies
  }

  async function doneEdit() {
    if (await editAutosave.flush()) exitEdit();
  }

  // Upload a bathymetry GeoTIFF as multipart/form-data. The openapi-fetch client doesn't
  // model FormData bodies, so this uses plain fetch — same-origin API, credentials
  // for the session cookie, and the session CSRF token (csrfToken_, the same token the
  // client's onRequest middleware attaches on unsafe methods).
  async function uploadSurvey() {
    if (!surveyFile) {
      flash.error("Choose a GeoTIFF file first.");
      return;
    }
    const offset = Number(lowWaterOffsetM);
    if (!Number.isFinite(offset)) {
      flash.error("Enter a numeric low-water offset (m).");
      return;
    }
    setUploading(true);
    try {
      const fd = new FormData();
      fd.append("file", surveyFile);
      if (surveyName.trim()) fd.append("name", surveyName.trim());
      fd.append("lowWaterOffsetM", String(offset));
      fd.append("verticalDatum", verticalDatum.trim() || "NAVD88");
      const res = await fetch(apiUrl("/admin/depth-survey"), {
        method: "POST",
        credentials: "include",
        headers: { "X-CSRF-Token": await csrfToken_() },
        body: fd,
      });
      if (res.status === 200) {
        setSurvey((await res.json()) as DepthSurvey);
        setSurveyFile(null);
        flash.success("Depth survey uploaded.");
        await refetch();
      } else if (res.status === 400) {
        flash.error("Couldn't read that survey — the GeoTIFF must use a projected (metric) CRS.");
      } else if (res.status === 413) {
        flash.error("That file is too large to upload.");
      } else {
        flash.error("Couldn't upload the survey.");
      }
    } catch {
      flash.error("Couldn't upload the survey.");
    } finally {
      setUploading(false);
    }
  }

  async function removeSurvey() {
    await api.DELETE("/admin/depth-survey");
    setSurvey(null);
    flash.success("Depth survey removed.");
    await refetch();
    if (showSurveyArchive) await loadSurveyArchive();
  }

  async function restoreDepthSurvey(id: string) {
    setRestoringSurveyKey(`depth:${id}`);
    try {
      const { data: restored, response } = await api.POST("/admin/depth-survey/{id}/restore", {
        params: { path: { id } },
      });
      if (!response.ok || !restored) {
        flash.error("Could not restore depth survey.");
        return;
      }
      setSurvey(restored);
      flash.success("Depth survey restored.");
      await Promise.all([refetch(), loadSurveyArchive()]);
    } finally {
      setRestoringSurveyKey(null);
    }
  }

  // Upload a side-scan sonar RGB GeoTIFF (display-only backdrop) as multipart/form-data, same
  // plain-fetch + CSRF pattern as uploadSurvey. No datum/offset — it's imagery, not bathymetry.
  // The server STREAMS the (large) file to staging and returns a job (202); a background worker
  // ingests it in windows. We then poll the job for progress + completion (pollSonarJob).
  async function uploadSonar() {
    if (!sonarFile) {
      flash.error("Choose a sonar GeoTIFF file first.");
      return;
    }
    setSonarUploading(true);
    try {
      const fd = new FormData();
      // name BEFORE file: the server streams the file part directly to object storage and reads
      // the name from the part it sees first (see handleSonarSurveyUpload).
      if (sonarName.trim()) fd.append("name", sonarName.trim());
      fd.append("file", sonarFile);
      const res = await fetch(apiUrl("/admin/sonar-survey"), {
        method: "POST",
        credentials: "include",
        headers: { "X-CSRF-Token": await csrfToken_() },
        body: fd,
      });
      if (res.status === 202) {
        setSonarJob((await res.json()) as IngestJob);
        setSonarFile(null);
        flash.info("Sonar upload received — ingesting in the background…");
        if (sonarPollRef.current) clearTimeout(sonarPollRef.current);
        sonarPollRef.current = setTimeout(() => void pollSonarJob(true), 1500);
      } else if (res.status === 413) {
        flash.error("That file is too large to upload.");
      } else {
        flash.error("Couldn't upload the sonar imagery.");
      }
    } catch {
      flash.error("Couldn't upload the sonar imagery.");
    } finally {
      setSonarUploading(false);
    }
  }

  async function removeSonar() {
    await api.DELETE("/admin/sonar-survey");
    setSonar(null);
    flash.success("Sonar imagery removed.");
    await refetch();
    if (showSurveyArchive) await loadSurveyArchive();
  }

  async function restoreSonarSurvey(id: string) {
    setRestoringSurveyKey(`sonar:${id}`);
    try {
      const { data: restored, response } = await api.POST("/admin/sonar-survey/{id}/restore", {
        params: { path: { id } },
      });
      if (!response.ok || !restored) {
        flash.error("Could not restore sonar imagery.");
        return;
      }
      setSonar(restored);
      flash.success("Sonar imagery restored.");
      await Promise.all([refetch(), loadSurveyArchive()]);
    } finally {
      setRestoringSurveyKey(null);
    }
  }

  // ── Survey display layers (eelgrass / mooring blocks) — GeoJSON FeatureCollection uploads.
  // Unlike the bathymetry GeoTIFF (multipart), these are JSON so they go through the typed
  // openapi-fetch `api` client. fcCount reads the current layer's feature count (null = none).
  type SurveyKind = "eelgrass" | "mooring_block";
  const setCount = useCallback((kind: SurveyKind, n: number | null) => {
    if (kind === "eelgrass") setEelgrassCount(n);
    else setBlockCount(n);
  }, []);

  const loadSurveyLayer = useCallback(async (kind: SurveyKind) => {
    const { data, response } = await api.GET("/admin/survey-layer/{kind}", { params: { path: { kind } } });
    const fc = response.status === 200 ? (data as { features?: unknown[] } | undefined) : undefined;
    setCount(kind, Array.isArray(fc?.features) ? fc!.features!.length : null);
  }, [setCount]);
  useEffect(() => {
    void loadSurveyLayer("eelgrass");
    void loadSurveyLayer("mooring_block");
  }, [loadSurveyLayer]);

  // Read a chosen GeoJSON file, parse it, and import it (replacing the kind). On success
  // flash the returned featureCount and refresh the map so the new layer renders.
  async function uploadSurveyLayer(kind: SurveyKind, file: File, label: string) {
    let fc: unknown;
    try {
      fc = JSON.parse(await file.text());
    } catch {
      flash.error("Not valid GeoJSON.");
      return;
    }
    const { data, error } = await api.POST("/admin/survey-layer/{kind}", {
      params: { path: { kind } },
      // The contract types SurveyLayerInput as a loose object (additionalProperties); the
      // parsed FeatureCollection satisfies it. Cast to the generated input type, not `any`.
      body: fc as components["schemas"]["SurveyLayerInput"],
    });
    if (error || !data) {
      flash.error(`Couldn't import the ${label}.`);
      return;
    }
    setCount(kind, data.featureCount);
    flash.success(`Imported ${data.featureCount} ${label} features.`);
    await refetch();
  }

  async function removeSurveyLayer(kind: SurveyKind, label: string) {
    await api.DELETE("/admin/survey-layer/{kind}", { params: { path: { kind } } });
    setCount(kind, null);
    flash.success(`Removed ${label}.`);
    await refetch();
    if (showSurveyArchive) await loadSurveyArchive();
  }

  async function restoreSurveyLayer(layer: ArchivedSurveyLayer) {
    const label = layer.kind === "mooring_block" ? "mooring blocks" : layer.kind;
    setRestoringSurveyKey(`layer:${layer.kind}:${layer.removedAt}`);
    try {
      const { data: res, response } = await api.POST("/admin/survey-layer/{kind}/restore", {
        params: { path: { kind: layer.kind } },
        body: { removedAt: layer.removedAt },
      });
      if (!response.ok || !res) {
        flash.error(`Could not restore ${label}.`);
        return;
      }
      setCount(layer.kind as SurveyKind, res.featureCount);
      flash.success(`Restored ${res.featureCount} ${label} features.`);
      await Promise.all([refetch(), loadSurveyArchive()]);
    } finally {
      setRestoringSurveyKey(null);
    }
  }

  const validateSettings = useCallback((): boolean => {
    return (
      validateNonNegNumber(swingRef.current, false) &&
      validateNonNegNumber(keelRef.current, false) &&
      runeLen(descriptionRef.current) <= MAX_DESCRIPTION_LEN &&
      runeLen(seasonRef.current) <= MAX_SEASON_LEN &&
      runeLen(vhfChannelRef.current) <= MAX_VHF_LEN
    );
  }, [validateNonNegNumber]);

  const putSettings = useCallback(
    async (includeMapView: boolean) => {
      const d = dataRef.current;
      const map = mapRef.current;
      const c = includeMapView ? map?.getCenter() : undefined;
      const u = unitRef.current;
      const res = await api.PUT("/admin/harbor/settings", {
        body: {
          defaultReservedRadiusM: d?.settings.defaultReservedRadiusM ?? 15,
          ownershipVisibility: d?.settings.ownershipVisibility ?? "occupancy_only",
          defaultZoom: includeMapView ? (map?.getZoom() ?? d?.settings.defaultZoom ?? 14) : (d?.settings.defaultZoom ?? 14),
          centerLng: includeMapView ? (c?.lng ?? d?.settings.centerLng ?? null) : (d?.settings.centerLng ?? null),
          centerLat: includeMapView ? (c?.lat ?? d?.settings.centerLat ?? null) : (d?.settings.centerLat ?? null),
          mooringSwingAllowanceM: unitToMeters(Number(swingRef.current), u),
          depthSafetyMarginM: unitToMeters(Number(keelRef.current), u),
          depthUnit: u,
          description: descriptionRef.current.trim(),
          season: seasonRef.current.trim(),
          vhfChannel: vhfChannelRef.current.trim(),
        },
      });
      if (!res.response.ok) {
        const msg = serverMessage(res.error) ?? "Could not save harbor settings.";
        const field = serverField(res.error);
        if (field === "description" || field === "season" || field === "vhfChannel") {
          setSettingsFieldErrorRef.current(field, msg);
        }
        return { ok: false, error: msg };
      }
      await refetch();
      return { ok: true };
    },
    [mapRef, refetch],
  );

  const settingsAutosave = useAutosave({
    save: () => putSettings(false),
    validate: validateSettings,
  });

  function handleDepthUnitChange(nextUnit: DepthUnit) {
    const prevUnit = unitRef.current;
    if (nextUnit === prevUnit) return;

    if (validateNonNegNumber(swingRef.current, false)) {
      const meters = unitToMeters(Number(swingRef.current), prevUnit);
      const converted = String(Number(metersToUnit(meters, nextUnit).toFixed(2)));
      setSwingAllowance(converted);
      swingRef.current = converted;
    }

    if (validateNonNegNumber(keelRef.current, false)) {
      const meters = unitToMeters(Number(keelRef.current), prevUnit);
      const converted = String(Number(metersToUnit(meters, nextUnit).toFixed(2)));
      setKeelClearance(converted);
      keelRef.current = converted;
    }

    const convertField = (raw: string): string => {
      if (raw.trim() === "" || !validateNonNegNumber(raw, false)) return raw;
      return formatRadiusDisplay(unitToMeters(Number(raw), prevUnit), nextUnit);
    };

    const nextOpts = {
      ...mooringOptsRef.current,
      reservedRadiusM: convertField(mooringOptsRef.current.reservedRadiusM),
      measuredDepthM: convertField(mooringOptsRef.current.measuredDepthM),
      shallowestSwingDepthM: convertField(mooringOptsRef.current.shallowestSwingDepthM),
    };
    setMooringOpts(nextOpts);
    mooringOptsRef.current = nextOpts;

    const nextEdit = {
      ...mooringEditRef.current,
      reservedRadiusM: convertField(mooringEditRef.current.reservedRadiusM),
      measuredDepthM: convertField(mooringEditRef.current.measuredDepthM),
      shallowestSwingDepthM: convertField(mooringEditRef.current.shallowestSwingDepthM),
    };
    setMooringEdit(nextEdit);
    mooringEditRef.current = nextEdit;

    setDepthUnit(nextUnit);
    unitRef.current = nextUnit;
    void settingsAutosave.saveNow();
  }

  async function setMapStartView() {
    if (!validateSettings()) {
      if (!validateNonNegNumber(swingRef.current, false)) {
        settingsErrors.setFieldError("swingAllowance", "Enter a number that is 0 or more.");
      }
      if (!validateNonNegNumber(keelRef.current, false)) {
        settingsErrors.setFieldError("keelClearance", "Enter a number that is 0 or more.");
      }
      if (runeLen(descriptionRef.current) > MAX_DESCRIPTION_LEN) {
        settingsErrors.setFieldError("description", "Enter at most 400 characters.");
      }
      if (runeLen(seasonRef.current) > MAX_SEASON_LEN) {
        settingsErrors.setFieldError("season", "Enter at most 120 characters.");
      }
      if (runeLen(vhfChannelRef.current) > MAX_VHF_LEN) {
        settingsErrors.setFieldError("vhfChannel", "Enter at most 40 characters.");
      }
      return;
    }
    setSavingStartView(true);
    try {
      settingsAutosave.reset();
      const res = await putSettings(true);
      if (res.ok) {
        flash.success("Map start view updated.");
      } else {
        flash.error(res.error ?? "Could not save map start view.");
      }
    } finally {
      setSavingStartView(false);
    }
  }

  const moorings = featuresOf(data?.moorings);
  const restricted = featuresOf(data?.restrictedAreas);
  const mooringFields = featuresOf(data?.mooringFields);

  // Suggested default name for the next drawn feature (next sequential number). The
  // input shows the admin's override if they typed one, else this live default.
  const suggestedName = (t: Target): string => {
    if (t === "restricted") return `Restricted area ${restricted.length + 1}`;
    if (t === "mooring-field") return `Mooring field ${mooringFields.length + 1}`;
    if (t === "mooring") return `Mooring ${moorings.length + 1}`;
    return "";
  };
  const effectiveDrawName = drawNameOverride ?? suggestedName(active);
  effectiveDrawNameRef.current = effectiveDrawName;

  // Type label + accent color for the "Editing …" panel header + the list edit links.
  // Colors come from the shared FEATURE_STYLES (restricted/field) or the tenant brand.
  const kindMeta = (kind: string): { label: string; color: string } => {
    if (kind === "restricted") return { label: "Restricted area", color: FEATURE_STYLES.restricted.color };
    if (kind === "mooring-field") return { label: "Mooring field", color: FEATURE_STYLES["mooring-field"].color };
    if (kind === "mooring") return { label: "Mooring", color: brand };
    if (kind === "paton") return { label: "PATON", color: "#0D1B1E" };
    return { label: "Harbor", color: brand };
  };
  const editing = editor.target ? { ...editor.target, ...kindMeta(editor.target.kind) } : null;
  const editingMooring = editing?.kind === "mooring";
  const editingPaton = editing?.kind === "paton";
  const editingUnclaimedMooring = editingMooring && isUnclaimedMooring(mooringEdit.status, mooringEdit.ownerUserId);
  const newUnclaimedMooring = !editing && active === "mooring" && isUnclaimedMooring(mooringOpts.status, mooringOpts.ownerUserId);
  const swingAllowanceM = data?.settings.mooringSwingAllowanceM ?? 5;
  const defaultRadiusM = data?.settings.defaultReservedRadiusM ?? 15;

  const editPreviewRadiusM = useMemo(() => {
    if (!editingUnclaimedMooring) return null;
    return effectiveRadiusMeters(mooringEdit.reservedRadiusM, mooringEdit.ratedCapacityFt, depthUnit, swingAllowanceM);
  }, [editingUnclaimedMooring, mooringEdit.reservedRadiusM, mooringEdit.ratedCapacityFt, depthUnit, swingAllowanceM]);

  const newLatNum = Number(latlng.lat);
  const newLngNum = Number(latlng.lng);
  const newLatLngValid =
    newUnclaimedMooring &&
    latlng.lat.trim() !== "" &&
    latlng.lng.trim() !== "" &&
    Number.isFinite(newLatNum) &&
    Number.isFinite(newLngNum) &&
    newLatNum >= -90 &&
    newLatNum <= 90 &&
    newLngNum >= -180 &&
    newLngNum <= 180;
  const newPreviewRadiusM = useMemo(() => {
    if (!newUnclaimedMooring) return null;
    return effectiveRadiusMeters(mooringOpts.reservedRadiusM, mooringOpts.ratedCapacityFt, depthUnit, swingAllowanceM);
  }, [newUnclaimedMooring, mooringOpts.reservedRadiusM, mooringOpts.ratedCapacityFt, depthUnit, swingAllowanceM]);

  // Run live placement validation for the New mooring Lat/Lng preview when valid coords + radius/LOA are entered.
  useEffect(() => {
    if (!newLatLngValid || (parsePositiveLoa(mooringOpts.ratedCapacityFt) === null && newPreviewRadiusM === null)) {
      cancelNewValidation();
      return;
    }
    newThrottledValidateRef.current?.({
      lng: newLngNum,
      lat: newLatNum,
      loaRaw: mooringOpts.ratedCapacityFt,
      draftRaw: mooringOpts.draftFt,
      radiusRaw: mooringOpts.reservedRadiusM,
      radiusManual: newRadiusManualRef.current,
      unit: depthUnit,
    });
  }, [newLatLngValid, newLngNum, newLatNum, mooringOpts.ratedCapacityFt, mooringOpts.draftFt, mooringOpts.reservedRadiusM, newPreviewRadiusM, depthUnit, data, editing, cancelNewValidation]);

  const activeValidation = editingUnclaimedMooring ? liveValidation : newLatLngValid ? newValidation : null;
  const activePoint = editingUnclaimedMooring ? liveEditPoint : newLatLngValid ? ([newLngNum, newLatNum] as [number, number]) : null;
  const activeRadiusM = editingUnclaimedMooring ? (editPreviewRadiusM ?? liveValidation?.radiusM ?? null) : newLatLngValid ? (newPreviewRadiusM ?? newValidation?.radiusM ?? null) : null;

  const pinHasHazard = activeValidation
    ? activeValidation.reasons.some((r) => r === "too_close_to_mooring" || r === "too_shallow" || r === "in_restricted_area")
    : null;
  const editorPin: MapPin | null = activePoint && activeRadiusM && activeRadiusM > 0
    ? {
        lng: activePoint[0],
        lat: activePoint[1],
        radiusM: activeRadiusM,
        valid: activeValidation ? !pinHasHazard : null,
        draggable: false,
        hideMarker: editingUnclaimedMooring,
      }
    : null;

  const overlapMooringIds = useMemo(() => {
    if (!activePoint || !activeRadiusM || !activeValidation?.reasons.includes("too_close_to_mooring")) {
      return [];
    }
    const excludeId = editingMooring ? editing?.id : undefined;
    return findOverlappingMooringIds(activePoint, activeRadiusM, moorings, defaultRadiusM, excludeId);
  }, [activePoint, activeRadiusM, activeValidation, editingMooring, editing?.id, moorings, defaultRadiusM]);

  return (
    <div className="flex flex-col md:absolute md:inset-0 md:flex-row">
      <div className="relative h-[45vh] min-h-[260px] shrink-0 md:h-auto md:flex-1">
        <HarborMap
          size="full"
          data={data}
          brand={brand}
          admin
          label="Harbor editor map"
          editingPolygon={editor.editingPolygon}
          pin={editorPin}
          overlapMooringIds={overlapMooringIds}
          onReady={onReady}
        />
      </div>

      <aside className="w-full min-w-0 pb-24 bg-white border-t p-4 space-y-4 text-sm md:w-80 md:max-w-[40vw] md:h-full md:overflow-y-auto md:border-t-0 md:border-l md:pb-4">
        <h1 className="text-lg font-bold" style={{ color: brand }}>Manage harbor</h1>
        {hint && <div className="rounded-sm bg-slate-100 px-2 py-1 text-slate-600">{hint}</div>}

        {/* ── Pinned "Editing …" panel: the ONE place any existing feature is edited.
            Always names the exact feature (color-coded type chip + its name) so it's clear
            what you're changing. Name + shape (+ mooring details) save together. ── */}
        {editing && (
          <div ref={editPanelRef}>
          <Card className={`border-2 p-3 space-y-3 ${editingPaton ? "tideline-glass-place tideline-type" : ""}`} style={{ borderColor: editing.color, background: editingPaton ? undefined : "#f8fafc" }}>
            <div className="flex flex-wrap items-center gap-2">
              <span className="inline-block w-2.5 h-2.5 rounded-full shrink-0" style={{ background: editing.color }} />
              <span className="text-xs font-semibold uppercase tracking-wide" style={{ color: editing.color }}>
                Editing {editing.label}
              </span>
            </div>
            {editingPaton ? (
              <PatonFieldsGrid
                compact
                values={patonEdit}
                onChange={(next) => {
                  setPatonEdit(next);
                  patonEditRef.current = next;
                  editErrors.clearField("aidName");
                  editAutosave.schedule();
                }}
                onBlur={() => void editAutosave.flush()}
                errors={editErrors.errors}
                idPrefix="harbor-edit-paton"
              />
            ) : (
            <label className="block text-xs font-medium text-slate-600">{editingMooring ? "Label" : "Name"}
              <input
                className="w-full border rounded-sm px-2 py-1 mt-0.5 font-normal text-slate-800"
                value={editingMooring ? mooringEdit.label : editName}
                onChange={(e) => {
                  const val = e.target.value;
                  if (editingMooring) {
                    const next = { ...mooringEdit, label: val };
                    setMooringEdit(next);
                    mooringEditRef.current = next;
                  } else {
                    setEditName(val);
                    editNameRef.current = val;
                  }
                  editAutosave.schedule();
                }}
                onBlur={() => void editAutosave.flush()}
              />
            </label>
            )}

            {editingMooring && (
              <>
                <div className="block text-xs font-medium text-slate-600">Status
                  <div className="mt-0.5 font-normal text-slate-800">
                    {MOORING_STATUS_LABELS[mooringEdit.status as keyof typeof MOORING_STATUS_LABELS] ?? mooringEdit.status}
                  </div>
                  <p className="mt-0.5 text-[11px] font-normal text-slate-500">
                    Derived from permits. Use Physical state for gear condition.
                  </p>
                </div>
                <label className="block text-xs font-medium text-slate-600">Physical state
                  <select
                    className={`w-full border ${fieldBorder(editErrors.errors.physicalState)} rounded-sm px-2 py-1 mt-0.5 font-normal`}
                    aria-invalid={Boolean(editErrors.errors.physicalState)}
                    value={mooringEdit.physicalState}
                    onChange={(e) => {
                      const next = { ...mooringEdit, physicalState: e.target.value as MooringPhysicalState };
                      setMooringEdit(next);
                      mooringEditRef.current = next;
                      editErrors.clearField("physicalState");
                      void editAutosave.saveNow();
                    }}
                  >
                    {MOORING_PHYSICAL_STATE_OPTIONS.map((ps) => <option key={ps} value={ps}>{MOORING_PHYSICAL_STATE_LABELS[ps]}</option>)}
                  </select>
                  <FieldError msg={editErrors.errors.physicalState} />
                </label>
                {/* The holder comes from the permit. Assigning a mooring to someone is a permit
                    (with its fee and record), so it is done with Issue a permit, not here. */}
                <div className="text-xs font-medium text-slate-600">
                  Holder
                  <div className="mt-0.5 font-normal text-slate-800">
                    {(() => {
                      const u = users.find((x) => x.id === mooringEdit.ownerUserId);
                      return u ? u.displayName || u.email : "None";
                    })()}
                  </div>
                  {!mooringEdit.ownerUserId && editing?.id && (
                    <Link to={`/console/issue?mooring=${editing.id}`} className="mt-0.5 inline-block font-normal underline" style={{ color: brand }}>
                      Assign it with Issue a permit →
                    </Link>
                  )}
                </div>
                {editingUnclaimedMooring && (
                  <>
                    <label className="block text-xs font-medium text-slate-600">Target boat LOA (ft, optional)
                      <input
                        type="number"
                        min={0}
                        max={MAX_TARGET_LOA_FT}
                        step="any"
                        placeholder="e.g. 30"
                        className={`w-full min-w-0 border ${fieldBorder(editErrors.errors.ratedCapacityFt)} rounded-sm px-2 py-1 mt-0.5 font-normal`}
                        value={mooringEdit.ratedCapacityFt}
                        onChange={(e) => {
                          const val = e.target.value;
                          const trimmed = val.trim();
                          const loa = parsePositiveLoa(val);
                          let nextRadius = mooringEdit.reservedRadiusM;
                          if (!editRadiusManualRef.current) {
                            nextRadius = loa != null
                              ? formatRadiusDisplay(swingRadiusFromLoaM(loa, swingAllowanceM), unitRef.current)
                              : "";
                          }
                          const next = { ...mooringEdit, ratedCapacityFt: val, reservedRadiusM: nextRadius };
                          setMooringEdit(next);
                          mooringEditRef.current = next;
                          if (trimmed !== "" && loa === null) {
                            editErrors.setFieldError("ratedCapacityFt", "Enter a boat length greater than 0 and at most 1000 ft.");
                            return;
                          }
                          editErrors.clearField("ratedCapacityFt");
                          editErrors.clearField("reservedRadius");
                          if (liveEditPoint && editing?.id) {
                            editThrottledValidateRef.current?.({
                              lng: liveEditPoint[0],
                              lat: liveEditPoint[1],
                              loaRaw: val,
                              draftRaw: next.draftFt,
                              radiusRaw: nextRadius,
                              radiusManual: editRadiusManualRef.current,
                              excludeMooringId: editing.id,
                              unit: unitRef.current,
                            });
                          }
                          editAutosave.schedule();
                        }}
                        onBlur={() => void editAutosave.flush()}
                      />
                      <FieldError msg={editErrors.errors.ratedCapacityFt} />
                    </label>
                    <label className="block text-xs font-medium text-slate-600">Draft override (ft, optional)
                      <input
                        type="number"
                        min={0}
                        max={MAX_DRAFT_FT}
                        step="any"
                        placeholder="Auto from LOA"
                        className={`w-full min-w-0 border ${fieldBorder(editErrors.errors.draftFt)} rounded-sm px-2 py-1 mt-0.5 font-normal`}
                        value={mooringEdit.draftFt}
                        onChange={(e) => {
                          const val = e.target.value;
                          const trimmed = val.trim();
                          const draft = parseDraftOverride(val);
                          const next = { ...mooringEdit, draftFt: val };
                          setMooringEdit(next);
                          mooringEditRef.current = next;
                          if (trimmed !== "" && draft === null) {
                            editErrors.setFieldError("draftFt", "Enter a draft between 0 and 100 ft.");
                            return;
                          }
                          editErrors.clearField("draftFt");
                          if (liveEditPoint && editing?.id) {
                            editThrottledValidateRef.current?.({
                              lng: liveEditPoint[0],
                              lat: liveEditPoint[1],
                              loaRaw: next.ratedCapacityFt,
                              draftRaw: val,
                              radiusRaw: next.reservedRadiusM,
                              radiusManual: editRadiusManualRef.current,
                              excludeMooringId: editing.id,
                              unit: unitRef.current,
                            });
                          }
                        }}
                      />
                      <FieldError msg={editErrors.errors.draftFt} />
                      <span className="block text-[11px] text-slate-400 mt-0.5 font-normal">
                        Leave blank to estimate draft from target LOA (15% of LOA, 1.5 to 12 ft).
                      </span>
                    </label>
                  </>
                )}
                <label className="block text-xs font-medium text-slate-600">Reserved radius ({depthUnit}, optional)
                  <input
                    className={`w-full min-w-0 border ${fieldBorder(editErrors.errors.reservedRadius)} rounded-sm px-2 py-1 mt-0.5 font-normal`}
                    value={mooringEdit.reservedRadiusM}
                    onChange={(e) => {
                      const val = e.target.value;
                      editRadiusManualRef.current = !(val.trim() === "" && mooringEdit.ratedCapacityFt.trim() === "");
                      const next = { ...mooringEdit, reservedRadiusM: val };
                      setMooringEdit(next);
                      mooringEditRef.current = next;
                      if (!validateNonNegNumber(val, true)) {
                        editErrors.setFieldError("reservedRadius", "Enter a number that is 0 or more.");
                        return;
                      }
                      editErrors.clearField("reservedRadius");
                      if (editingUnclaimedMooring && liveEditPoint && editing?.id) {
                        editThrottledValidateRef.current?.({
                          lng: liveEditPoint[0],
                          lat: liveEditPoint[1],
                          loaRaw: next.ratedCapacityFt,
                          draftRaw: next.draftFt,
                          radiusRaw: val,
                          radiusManual: editRadiusManualRef.current,
                          excludeMooringId: editing.id,
                          unit: unitRef.current,
                        });
                      }
                      editAutosave.schedule();
                    }}
                    onBlur={() => void editAutosave.flush()}
                  />
                  <FieldError msg={editErrors.errors.reservedRadius} />
                </label>
                {editingUnclaimedMooring && (liveValidation || editPreviewRadiusM != null) && (
                  <MooringValidationStatus
                    radiusM={editPreviewRadiusM ?? liveValidation?.radiusM ?? null}
                    validation={liveValidation}
                    depthUnit={depthUnit}
                  />
                )}
                {(!data?.settings.hasDepthSurvey || liveValidation?.minDepthM == null) && (
                  <div className="grid grid-cols-2 gap-2">
                    <label className="block text-xs font-medium text-slate-600">
                      Pin depth (MLLW, {depthUnit}, optional)
                      <input
                        className={`w-full min-w-0 border ${fieldBorder(editErrors.errors.measuredDepthM)} rounded-sm px-2 py-1 mt-0.5 font-normal`}
                        value={mooringEdit.measuredDepthM}
                        onChange={(e) => {
                          const val = e.target.value;
                          const next = { ...mooringEdit, measuredDepthM: val };
                          setMooringEdit(next);
                          mooringEditRef.current = next;
                          if (!validateNonNegNumber(val, true)) {
                            editErrors.setFieldError("measuredDepthM", "Enter a number that is 0 or more.");
                            return;
                          }
                          editErrors.clearField("measuredDepthM");
                          editAutosave.schedule();
                        }}
                        onBlur={() => void editAutosave.flush()}
                      />
                      <FieldError msg={editErrors.errors.measuredDepthM} />
                    </label>
                    <label className="block text-xs font-medium text-slate-600">
                      Shallowest swing depth (MLLW, {depthUnit}, optional)
                      <input
                        className={`w-full min-w-0 border ${fieldBorder(editErrors.errors.shallowestSwingDepthM)} rounded-sm px-2 py-1 mt-0.5 font-normal`}
                        value={mooringEdit.shallowestSwingDepthM}
                        onChange={(e) => {
                          const val = e.target.value;
                          const next = { ...mooringEdit, shallowestSwingDepthM: val };
                          setMooringEdit(next);
                          mooringEditRef.current = next;
                          if (!validateNonNegNumber(val, true)) {
                            editErrors.setFieldError("shallowestSwingDepthM", "Enter a number that is 0 or more.");
                            return;
                          }
                          editErrors.clearField("shallowestSwingDepthM");
                          editAutosave.schedule();
                        }}
                        onBlur={() => void editAutosave.flush()}
                      />
                      <FieldError msg={editErrors.errors.shallowestSwingDepthM} />
                    </label>
                  </div>
                )}
              </>
            )}

            {editing?.kind === "mooring-field" && (
              <div className="space-y-1">
                <label className="flex items-center gap-2 text-xs font-medium text-slate-600">
                  <input
                    type="checkbox"
                    checked={editFieldWaitlistOpen}
                    onChange={(e) => {
                      const next = e.target.checked;
                      setEditFieldWaitlistOpen(next);
                      editFieldWaitlistOpenRef.current = next;
                      void editAutosave.saveNow();
                    }}
                  />
                  <span>Field waitlist open</span>
                </label>
                <p className="text-[11px] text-slate-500">
                  Applicants can join this field's waitlist when open.
                </p>
              </div>
            )}

            <div>
              <div className="text-[11px] text-slate-500 mb-1">
                {editingMooring || editingPaton
                  ? "Drag the point on the map, or set its coordinates here (one lat, lng):"
                  : "Drag a vertex, pull an orange midpoint to add a point, right-click a vertex to remove it — or paste the boundary here (one lat, lng per line):"}
              </div>
              <textarea
                className={`w-full border ${fieldBorder(editErrors.errors.coords || editErrors.errors.permittedPoint)} rounded-sm px-2 py-1 font-mono text-xs ${editingMooring || editingPaton ? "h-12" : "h-28"}`}
                value={editor.coordText}
                onChange={(e) => {
                  const val = e.target.value;
                  editor.setCoordText(val);
                  const parsed = editor.parseCoordText(val);
                  if (!parsed) {
                    editGeomInvalidRef.current = true;
                    editErrors.setFieldError(
                      "coords",
                      editingMooring || editingPaton
                        ? "Enter one coordinate pair as lat, lng."
                        : "Enter at least 3 lines as lat, lng.",
                    );
                    return;
                  }
                  editGeomInvalidRef.current = false;
                  editErrors.clearField("coords");
                  editErrors.clearField("permittedPoint");
                  if (activeEditRef.current) activeEditRef.current.geom = parsed;
                  editor.setFeatureGeometry(parsed);
                  if (editingMooring && parsed.type === "Point") {
                    const coords = parsed.coordinates as [number, number];
                    setLiveEditPoint([coords[0], coords[1]]);
                    if (editingUnclaimedMooring && editing?.id) {
                      editThrottledValidateRef.current?.({
                        lng: coords[0],
                        lat: coords[1],
                        loaRaw: mooringEdit.ratedCapacityFt,
                        draftRaw: mooringEdit.draftFt,
                        radiusRaw: mooringEdit.reservedRadiusM,
                        radiusManual: editRadiusManualRef.current,
                        excludeMooringId: editing.id,
                        unit: unitRef.current,
                      });
                    }
                  }
                  editAutosave.schedule();
                }}
                onBlur={() => void editAutosave.flush()}
                spellCheck={false}
              />
              <FieldError msg={editErrors.errors.coords || editErrors.errors.permittedPoint} />
            </div>
            <div className="flex flex-wrap items-center gap-2">
              <Button type="button" size="sm" onClick={() => void doneEdit()} className="text-xs">Done</Button>
              <SaveStatus status={editAutosave.status} error={editAutosave.error} onRetry={() => void editAutosave.retry()} />
            </div>
          </Card>
          </div>
        )}

        {/* ── Add to the map (hidden while editing, so the edit panel stands alone) ── */}
        {!editing && (
          <div className="space-y-3 min-w-0">
            <div className="font-medium text-slate-700">Add to the map</div>
            <div className="space-y-1.5">
              <input className="w-full min-w-0 border rounded-sm px-2 py-1.5" placeholder="New harbor name (e.g. West Neck)" value={newHarborName} onChange={(e) => setNewHarborName(e.target.value)} />
              <Button size="sm" onClick={startNewHarbor} className="text-xs max-w-full whitespace-normal">Draw harbor</Button>
            </div>
            <div className="min-w-0">
              <div className="text-xs text-slate-500 mb-1">…or draw a zone / mooring / PATON:</div>
              <div className="flex flex-wrap gap-1.5">
                {(["restricted", "mooring-field", "mooring", "paton"] as Target[]).map((t) => (
                  <button key={t} onClick={() => chooseTarget(t)}
                    className="min-w-0 rounded-sm border px-2.5 py-1.5 text-xs leading-tight whitespace-normal text-center"
                    style={active === t ? { background: t === "paton" ? "#0D1B1E" : brand, color: "#fff", borderColor: t === "paton" ? "#0D1B1E" : brand } : {}}>
                    {t === "mooring-field" ? "Mooring field" : t === "restricted" ? "Restricted" : t === "paton" ? "PATON" : "Mooring"}
                  </button>
                ))}
              </div>
              <p className="text-xs text-slate-400 mt-1">
                {active === "harbor" ? "Click vertices on the map, double-click to finish the boundary."
                  : active === "mooring" ? "Click the map to place a mooring."
                  : active === "paton" ? "Click the map to place a PATON permitted station, or enter coordinates below."
                  : "Click to add vertices; double-click to finish the polygon."}
              </p>
              {active !== "harbor" && active !== "paton" && (
                <label className="block mt-2 text-xs text-slate-600">
                  {active === "mooring" ? "Mooring number (the next one you place)" : "Name (the next one you draw)"}
                  <input
                    className="w-full border rounded-sm px-2 py-1 mt-0.5"
                    value={effectiveDrawName}
                    onChange={(e) => setDrawNameOverride(e.target.value)}
                  />
                </label>
              )}
              {active === "mooring-field" && (
                <label className="mt-2 flex items-center gap-2 text-xs text-slate-600">
                  <input
                    type="checkbox"
                    checked={newFieldWaitlistOpen}
                    onChange={(e) => {
                      const next = e.target.checked;
                      setNewFieldWaitlistOpen(next);
                      newFieldWaitlistOpenRef.current = next;
                    }}
                  />
                  <span>Open waitlist for this field</span>
                </label>
              )}
            </div>

            {/* PATON placement details (CG-2554) — Tideline glass card */}
            {active === "paton" && (
              <div className="tideline-glass-place tideline-type rounded-xl p-3 space-y-2.5 min-w-0">
                <div className="text-xs font-semibold text-[#0D1B1E]">New PATON (CG-2554)</div>
                <PatonFieldsGrid
                  compact
                  values={patonForm}
                  onChange={(next) => {
                    setPatonForm(next);
                    patonFormRef.current = next;
                    patonCreateErrors.clearField("aidName");
                  }}
                  errors={patonCreateErrors.errors}
                  idPrefix="harbor-new-paton"
                />
                <div className="grid grid-cols-2 gap-1.5">
                  <label className="block min-w-0 text-xs font-medium text-[#3F5157]" htmlFor="harbor-new-paton-lat">
                    Permitted lat
                    <input
                      id="harbor-new-paton-lat"
                      type="number"
                      step="any"
                      placeholder="42.0500"
                      className={`mt-1 w-full min-w-0 rounded-lg border ${fieldBorder(patonCreateErrors.errors.permittedPoint)} bg-[#FBFCFB] px-2 py-1.5 text-xs tideline-mono`}
                      value={patonLatLng.lat}
                      onChange={(e) => {
                        setPatonLatLng({ ...patonLatLng, lat: e.target.value });
                        patonCreateErrors.clearField("permittedPoint");
                      }}
                    />
                  </label>
                  <label className="block min-w-0 text-xs font-medium text-[#3F5157]" htmlFor="harbor-new-paton-lng">
                    Permitted lng
                    <input
                      id="harbor-new-paton-lng"
                      type="number"
                      step="any"
                      placeholder="-70.1800"
                      className={`mt-1 w-full min-w-0 rounded-lg border ${fieldBorder(patonCreateErrors.errors.permittedPoint)} bg-[#FBFCFB] px-2 py-1.5 text-xs tideline-mono`}
                      value={patonLatLng.lng}
                      onChange={(e) => {
                        setPatonLatLng({ ...patonLatLng, lng: e.target.value });
                        patonCreateErrors.clearField("permittedPoint");
                      }}
                    />
                  </label>
                </div>
                <FieldError msg={patonCreateErrors.errors.permittedPoint} />
                <button
                  type="button"
                  onClick={() => void addPatonByLatLng()}
                  className="w-full rounded-lg bg-[#C8197C] px-3 py-2 text-xs font-semibold text-[#FBFCFB] hover:bg-[#A8146A]"
                >
                  Add PATON
                </button>
              </div>
            )}

            {/* Mooring placement details — only relevant while placing moorings. */}
            {active === "mooring" && (
              <div className="border-t pt-3 space-y-2 min-w-0">
                <div className="font-medium text-slate-700">New mooring details</div>
                <label className="block text-xs text-slate-600">Status
                  <select className="w-full min-w-0 border rounded-sm px-2 py-1 mt-0.5" value={mooringOpts.status}
                    onChange={(e) => {
                      const next = { ...mooringOpts, status: e.target.value };
                      setMooringOpts(next);
                      mooringOptsRef.current = next;
                      if (!isUnclaimedMooring(next.status, next.ownerUserId)) {
                        newMooringErrors.clearField("ratedCapacityFt");
                        newMooringErrors.clearField("draftFt");
                      }
                    }}>
                    {MOORING_STATUS_OPTIONS.map((s) => <option key={s} value={s}>{MOORING_STATUS_LABELS[s]}</option>)}
                  </select>
                </label>
                <label className="block text-xs text-slate-600">Physical state
                  <select
                    className={`w-full min-w-0 border ${fieldBorder(newMooringErrors.errors.physicalState)} rounded-sm px-2 py-1 mt-0.5`}
                    aria-invalid={Boolean(newMooringErrors.errors.physicalState)}
                    value={mooringOpts.physicalState}
                    onChange={(e) => {
                      const next = { ...mooringOpts, physicalState: e.target.value as MooringPhysicalState };
                      setMooringOpts(next);
                      mooringOptsRef.current = next;
                      newMooringErrors.clearField("physicalState");
                    }}
                  >
                    {MOORING_PHYSICAL_STATE_OPTIONS.map((ps) => <option key={ps} value={ps}>{MOORING_PHYSICAL_STATE_LABELS[ps]}</option>)}
                  </select>
                  <FieldError msg={newMooringErrors.errors.physicalState} />
                </label>
                <label className="block text-xs text-slate-600">Owner
                  <select className="w-full min-w-0 border rounded-sm px-2 py-1 mt-0.5" value={mooringOpts.ownerUserId}
                    onChange={(e) => {
                      const next = { ...mooringOpts, ownerUserId: e.target.value };
                      setMooringOpts(next);
                      mooringOptsRef.current = next;
                      if (!isUnclaimedMooring(next.status, next.ownerUserId)) {
                        newMooringErrors.clearField("ratedCapacityFt");
                        newMooringErrors.clearField("draftFt");
                      }
                    }}>
                    <option value="">— none —</option>
                    {users.map((u) => <option key={u.id} value={u.id}>{u.displayName || u.email}</option>)}
                  </select>
                </label>
                {newUnclaimedMooring && (
                  <>
                    <label className="block text-xs text-slate-600">Target boat LOA (ft, optional)
                      <input
                        type="number"
                        min={0}
                        max={MAX_TARGET_LOA_FT}
                        step="any"
                        placeholder="e.g. 30"
                        className={`w-full min-w-0 border ${fieldBorder(newMooringErrors.errors.ratedCapacityFt)} rounded-sm px-2 py-1 mt-0.5`}
                        value={mooringOpts.ratedCapacityFt}
                        onChange={(e) => {
                          const val = e.target.value;
                          const trimmed = val.trim();
                          const loa = parsePositiveLoa(val);
                          let nextRadius = mooringOpts.reservedRadiusM;
                          if (!newRadiusManualRef.current) {
                            nextRadius = loa != null
                              ? formatRadiusDisplay(swingRadiusFromLoaM(loa, swingAllowanceM), unitRef.current)
                              : "";
                          }
                          setMooringOpts({ ...mooringOpts, ratedCapacityFt: val, reservedRadiusM: nextRadius });
                          if (trimmed !== "" && loa === null) {
                            newMooringErrors.setFieldError("ratedCapacityFt", "Enter a boat length greater than 0 and at most 1000 ft.");
                          } else {
                            newMooringErrors.clearField("ratedCapacityFt");
                            newMooringErrors.clearField("reservedRadius");
                          }
                        }}
                      />
                      <FieldError msg={newMooringErrors.errors.ratedCapacityFt} />
                    </label>
                    <label className="block text-xs text-slate-600">Draft override (ft, optional)
                      <input
                        type="number"
                        min={0}
                        max={MAX_DRAFT_FT}
                        step="any"
                        placeholder="Auto from LOA"
                        className={`w-full min-w-0 border ${fieldBorder(newMooringErrors.errors.draftFt)} rounded-sm px-2 py-1 mt-0.5`}
                        value={mooringOpts.draftFt}
                        onChange={(e) => {
                          const val = e.target.value;
                          const trimmed = val.trim();
                          setMooringOpts({ ...mooringOpts, draftFt: val });
                          if (trimmed !== "" && parseDraftOverride(val) === null) {
                            newMooringErrors.setFieldError("draftFt", "Enter a draft between 0 and 100 ft.");
                          } else {
                            newMooringErrors.clearField("draftFt");
                          }
                        }}
                      />
                      <FieldError msg={newMooringErrors.errors.draftFt} />
                      <span className="block text-[11px] text-slate-400 mt-0.5">
                        Leave blank to estimate draft from target LOA (15% of LOA, 1.5 to 12 ft).
                      </span>
                    </label>
                  </>
                )}
                <label className="block text-xs text-slate-600">Reserved radius ({depthUnit}, optional)
                  <input
                    className={`w-full min-w-0 border ${fieldBorder(newMooringErrors.errors.reservedRadius)} rounded-sm px-2 py-1 mt-0.5`}
                    value={mooringOpts.reservedRadiusM}
                    onChange={(e) => {
                      const val = e.target.value;
                      newRadiusManualRef.current = !(val.trim() === "" && mooringOpts.ratedCapacityFt.trim() === "");
                      setMooringOpts({ ...mooringOpts, reservedRadiusM: val });
                      if (!validateNonNegNumber(val, true)) {
                        newMooringErrors.setFieldError("reservedRadius", "Enter a number that is 0 or more.");
                      } else {
                        newMooringErrors.clearField("reservedRadius");
                      }
                    }}
                  />
                  <FieldError msg={newMooringErrors.errors.reservedRadius} />
                </label>
                {newUnclaimedMooring && (newPreviewRadiusM != null || (newLatLngValid && newValidation)) && (
                  <MooringValidationStatus
                    radiusM={newPreviewRadiusM ?? newValidation?.radiusM ?? null}
                    validation={newLatLngValid ? newValidation : null}
                    depthUnit={depthUnit}
                  />
                )}
                {(!data?.settings.hasDepthSurvey || newValidation?.minDepthM == null) && (
                  <div className="grid grid-cols-2 gap-2">
                    <label className="block text-xs text-slate-600">
                      Pin depth (MLLW, {depthUnit}, optional)
                      <input
                        className={`w-full min-w-0 border ${fieldBorder(newMooringErrors.errors.measuredDepthM)} rounded-sm px-2 py-1 mt-0.5`}
                        value={mooringOpts.measuredDepthM}
                        onChange={(e) => {
                          const val = e.target.value;
                          setMooringOpts({ ...mooringOpts, measuredDepthM: val });
                          if (!validateNonNegNumber(val, true)) {
                            newMooringErrors.setFieldError("measuredDepthM", "Enter a number that is 0 or more.");
                          } else {
                            newMooringErrors.clearField("measuredDepthM");
                          }
                        }}
                      />
                      <FieldError msg={newMooringErrors.errors.measuredDepthM} />
                    </label>
                    <label className="block text-xs text-slate-600">
                      Shallowest swing depth (MLLW, {depthUnit}, optional)
                      <input
                        className={`w-full min-w-0 border ${fieldBorder(newMooringErrors.errors.shallowestSwingDepthM)} rounded-sm px-2 py-1 mt-0.5`}
                        value={mooringOpts.shallowestSwingDepthM}
                        onChange={(e) => {
                          const val = e.target.value;
                          setMooringOpts({ ...mooringOpts, shallowestSwingDepthM: val });
                          if (!validateNonNegNumber(val, true)) {
                            newMooringErrors.setFieldError("shallowestSwingDepthM", "Enter a number that is 0 or more.");
                          } else {
                            newMooringErrors.clearField("shallowestSwingDepthM");
                          }
                        }}
                      />
                      <FieldError msg={newMooringErrors.errors.shallowestSwingDepthM} />
                    </label>
                  </div>
                )}
                <div className="mt-2 flex flex-wrap gap-1.5 items-end">
                  <label className="flex-1 min-w-0">Lat<input className="w-full min-w-0 border rounded-sm px-1 py-1" value={latlng.lat} onChange={(e) => setLatLng({ ...latlng, lat: e.target.value })} /></label>
                  <label className="flex-1 min-w-0">Lng<input className="w-full min-w-0 border rounded-sm px-1 py-1" value={latlng.lng} onChange={(e) => setLatLng({ ...latlng, lng: e.target.value })} /></label>
                  <Button size="sm" onClick={() => void addMooringByLatLng()} className="text-xs shrink-0">Add</Button>
                </div>
              </div>
            )}
          </div>
        )}

        {/* ── Existing features (read-only rows; edit opens the panel above, or Archived view restores) ── */}
        <div className="border-t pt-3">
          <Tabs
            label="Harbor items view"
            brand={brand}
            value={spatialView}
            onChange={(next) => {
              setSpatialView(next);
              if (next === "archived") void loadArchivedSpatial();
            }}
            tabs={[
              { key: "active", label: "Active" },
              { key: "archived", label: "Archived" },
            ]}
          />
        </div>

        {spatialView === "archived" ? (
          <div className="space-y-3" aria-label="Archived harbor items">
            {archivedHarbors === null ||
            archivedMoorings === null ||
            archivedRestricted === null ||
            archivedMooringFields === null ? (
              <p className="text-xs text-slate-400">Loading…</p>
            ) : (
              <>
                <ArchivedSpatialList
                  title={`Archived harbors (${archivedHarbors.length})`}
                  ariaLabel="Archived harbors"
                  items={archivedHarbors.map((h) => ({
                    id: h.id,
                    label: h.name || `Untitled (${h.id.slice(0, 8)})`,
                    removedAt: h.removedAt,
                    onRestore: () => void restoreSpatialItem("harbor", h.id, h.name || ""),
                  }))}
                />
                <ArchivedSpatialList
                  title={`Archived moorings (${archivedMoorings.length})`}
                  ariaLabel="Archived moorings"
                  items={archivedMoorings.map((m) => ({
                    id: m.id,
                    label: m.label || `Untitled (${m.id.slice(0, 8)})`,
                    removedAt: m.removedAt,
                    onRestore: () => void restoreSpatialItem("mooring", m.id, m.label || ""),
                  }))}
                />
                <ArchivedSpatialList
                  title={`Archived restricted areas (${archivedRestricted.length})`}
                  ariaLabel="Archived restricted areas"
                  items={archivedRestricted.map((r) => ({
                    id: r.id,
                    label: r.name || `Untitled (${r.id.slice(0, 8)})`,
                    removedAt: r.removedAt,
                    onRestore: () => void restoreSpatialItem("restricted", r.id, r.name || ""),
                  }))}
                />
                <ArchivedSpatialList
                  title={`Archived mooring fields (${archivedMooringFields.length})`}
                  ariaLabel="Archived mooring fields"
                  items={archivedMooringFields.map((f) => ({
                    id: f.id,
                    label: f.name || `Untitled (${f.id.slice(0, 8)})`,
                    removedAt: f.removedAt,
                    onRestore: () => void restoreSpatialItem("mooring-field", f.id, f.name || ""),
                  }))}
                />
              </>
            )}
          </div>
        ) : (
          <>
            <div>
              <div className="font-medium text-slate-700 mb-1">Harbors ({harbors.length})</div>
              <ul className="space-y-1">
                {harbors.map((h) => (
                  <li key={h.id} className="flex justify-between items-center gap-2">
                    <span className="flex-1 min-w-0 truncate text-slate-700">{h.name}</span>
                    <span className="flex gap-2 text-xs shrink-0">
                      <button onClick={() => startEdit(h)} className="hover:underline" style={{ color: brand }}>edit</button>
                      <button onClick={() => void deleteHarbor(h.id)} className="text-red-600 hover:underline">delete</button>
                    </span>
                  </li>
                ))}
                {harbors.length === 0 && <li className="text-slate-400 text-xs">none yet</li>}
              </ul>
            </div>

            <FeatureList title={`Moorings (${moorings.length})`} items={moorings} nameKey="label" editColor={brand}
              detailsHref={(id) => `/console/moorings/${encodeURIComponent(id)}`}
              onEdit={(id) => startEditMooring(id)}
              onDelete={(id) => void del("moorings", id)} />
            <FeatureList title={`Restricted areas (${restricted.length})`} items={restricted} nameKey="name" editColor={kindMeta("restricted").color}
              detailsHref={(id) => `/console/areas/restricted_area/${encodeURIComponent(id)}`}
              onEdit={(id) => { const f = restricted.find((x) => String(x.properties?.id) === id); if (f) startEditFeature("restricted", f, String(f.properties?.name ?? "restricted area")); }}
              onDelete={(id) => void del("restricted-areas", id)} />
            <FeatureList title={`Mooring fields (${mooringFields.length})`} items={mooringFields} nameKey="name" editColor={kindMeta("mooring-field").color}
              detailsHref={(id) => `/console/areas/mooring_field/${encodeURIComponent(id)}`}
              renderBadge={(f) => (
                <span className={`shrink-0 rounded-full px-1.5 py-0.5 text-[10px] font-medium ${f.properties?.waitlistOpen ? "bg-emerald-50 text-emerald-700" : "bg-slate-100 text-slate-600"}`}>
                  {f.properties?.waitlistOpen ? "Waitlist open" : "Waitlist closed"}
                </span>
              )}
              onEdit={(id) => { const f = mooringFields.find((x) => String(x.properties?.id) === id); if (f) startEditFeature("mooring-field", f, String(f.properties?.name ?? "mooring field")); }}
              onDelete={(id) => void del("mooring-fields", id)} />
          </>
        )}

        {/* ── Waterfront structures (3D display parts) ── */}
        <div className="border-t pt-3 min-w-0">
          <div className="flex flex-wrap items-center justify-between gap-2 mb-1">
            <span className="font-medium text-slate-700 min-w-0">Waterfront structures ({structures.length})</span>
            <button
              type="button"
              onClick={() => {
                const next = !showArchivedStructures;
                setShowArchivedStructures(next);
                if (next) void loadArchivedStructures();
              }}
              className="text-xs text-slate-600 hover:underline shrink-0"
            >
              {showArchivedStructures ? "Active" : "Archived"}
            </button>
          </div>
          {showArchivedStructures ? (
            <ul className="space-y-1.5">
              {archivedStructures.map((st) => (
                <li key={st.id} className="flex justify-between items-center gap-2">
                  <span className="flex-1 min-w-0 truncate text-slate-600">
                    {st.name}
                    <span className="ml-1 text-[11px] text-slate-400">({structureKindLabel(st.kind)})</span>
                  </span>
                  <button
                    type="button"
                    disabled={restoringStructureId === st.id}
                    onClick={() => void restoreStructure(st.id)}
                    className="text-xs font-medium text-[#0D1B1E] hover:underline shrink-0 disabled:opacity-50"
                  >
                    {restoringStructureId === st.id ? "Restoring…" : "Restore"}
                  </button>
                </li>
              ))}
              {archivedStructures.length === 0 && <li className="text-slate-400 text-xs">no archived structures</li>}
            </ul>
          ) : (
            <ul className="space-y-1">
              {structures.map((st) => (
                <li key={st.id} className="flex justify-between items-center gap-2">
                  <span className="flex-1 min-w-0 truncate text-slate-700">
                    {st.name}
                    <span className="ml-1 text-[11px] text-slate-400">({structureKindLabel(st.kind)})</span>
                  </span>
                  <span className="flex gap-2 text-xs shrink-0">
                    <button onClick={() => void deleteStructure(st.id)} className="text-red-600 hover:underline">delete</button>
                  </span>
                </li>
              ))}
              {structures.length === 0 && <li className="text-slate-400 text-xs">none yet</li>}
            </ul>
          )}
        </div>

        {/* ── PATONs (Private Aids to Navigation) ── */}
        <div className="border-t pt-3 min-w-0">
          <div className="flex flex-wrap items-center justify-between gap-2 mb-1">
            <span className="font-medium text-slate-700 min-w-0">PATONs ({patons.length})</span>
            <div className="flex items-center gap-2 shrink-0">
              <button
                type="button"
                onClick={() => {
                  const next = !showArchivedPatons;
                  setShowArchivedPatons(next);
                  if (next) void loadArchivedPatons();
                }}
                className="text-xs text-slate-600 hover:underline"
              >
                {showArchivedPatons ? "Active" : "Archived"}
              </button>
              <Link to="/console/patons" className="text-xs font-medium text-[#C8197C] hover:underline shrink-0">
                Field checks →
              </Link>
            </div>
          </div>
          {showArchivedPatons ? (
            <ul className="space-y-1.5">
              {archivedPatons.map((p) => (
                <li key={p.id} className="flex justify-between items-center gap-2">
                  <span className="flex-1 min-w-0 truncate text-slate-600">
                    {p.aidName}
                    {p.removedAt && <span className="ml-1 text-[11px] text-slate-400">({formatMoment(p.removedAt)})</span>}
                  </span>
                  <button
                    type="button"
                    disabled={restoringPatonId === p.id}
                    onClick={() => void restorePaton(p.id)}
                    className="text-xs font-medium text-[#0D1B1E] hover:underline shrink-0 disabled:opacity-50"
                  >
                    {restoringPatonId === p.id ? "Restoring…" : "Restore"}
                  </button>
                </li>
              ))}
              {archivedPatons.length === 0 && <li className="text-slate-400 text-xs">no archived PATONs</li>}
            </ul>
          ) : (
            <ul className="space-y-1.5">
              {patons.map((p) => {
                const status = patonStatusValue(p.latestStatus);
                const alert = patonIsAlertStatus(status);
                const glyph = PATON_STATUS_MARKERS[status].glyph;
                return (
                  <li key={p.id} className="flex justify-between items-center gap-2">
                    <span className="flex-1 min-w-0 truncate text-slate-700">
                      <span
                        aria-label={patonStatusLabel(status)}
                        className={`mr-1 ${alert ? "text-[#C8197C]" : "text-[#0D1B1E]"}`}
                      >
                        {glyph}
                      </span>
                      {p.aidName}
                    </span>
                    <span className="flex gap-2 text-xs shrink-0">
                      <Link to={`/console/patons/${p.id}`} className="text-[#3F5157] hover:underline">check</Link>
                      <button onClick={() => startEditPaton(p)} className="hover:underline text-[#0D1B1E]">edit</button>
                      <button onClick={() => void deletePaton(p.id)} className="text-red-600 hover:underline">delete</button>
                    </span>
                  </li>
                );
              })}
              {patons.length === 0 && <li className="text-slate-400 text-xs">none yet</li>}
            </ul>
          )}
        </div>

        <CatalogLayerPicker />

        {/* ── Survey data: the bathymetry GeoTIFF that drives depth validation ── */}
        <div className="border-t pt-3 space-y-2 min-w-0">
          <div className="font-medium text-slate-700">Survey data</div>
          {survey && (
            <Card className="p-3 space-y-1 text-xs text-slate-600 min-w-0">
              <div className="font-medium text-slate-800 break-words">{survey.name || "Bathymetry survey"}</div>
              <div>SRID: {survey.srid}</div>
              <div>Depth range: {survey.minDepthM.toFixed(1)}–{survey.maxDepthM.toFixed(1)} m (MLLW)</div>
              <div>Pixel size: {survey.pixelSizeM} m</div>
              <div>Datum: {survey.verticalDatum}</div>
              <div>Low-water offset: {survey.lowWaterOffsetM} m</div>
              <Button size="sm" variant="secondary" onClick={() => void removeSurvey()} className="text-xs mt-1 max-w-full whitespace-normal">
                Remove survey
              </Button>
            </Card>
          )}
          <div className="space-y-2 min-w-0">
            <label className="block min-w-0 text-xs text-slate-600">Bathymetry GeoTIFF
              <input
                type="file"
                accept=".tif,.tiff,image/tiff"
                className="w-full min-w-0 max-w-full text-xs mt-0.5"
                onChange={(e) => setSurveyFile(e.target.files?.[0] ?? null)}
              />
            </label>
            <label className="block min-w-0 text-xs text-slate-600">Survey name
              <input className="w-full min-w-0 border rounded-sm px-2 py-1 mt-0.5" value={surveyName} onChange={(e) => setSurveyName(e.target.value)} />
            </label>
            <label className="block min-w-0 text-xs text-slate-600">Low-water offset (m, MLLW in survey datum)
              <input
                type="number"
                step="any"
                className="w-full min-w-0 border rounded-sm px-2 py-1 mt-0.5"
                value={lowWaterOffsetM}
                onChange={(e) => setLowWaterOffsetM(e.target.value)}
              />
              <span className="block text-[11px] text-slate-400 mt-0.5">From NOAA VDatum for your harbor — e.g. Provincetown ≈ −1.45</span>
            </label>
            <label className="block min-w-0 text-xs text-slate-600">Vertical datum
              <input className="w-full min-w-0 border rounded-sm px-2 py-1 mt-0.5" value={verticalDatum} onChange={(e) => setVerticalDatum(e.target.value)} />
            </label>
            <Button size="sm" onClick={() => void uploadSurvey()} disabled={uploading} className="text-xs max-w-full whitespace-normal">
              {uploading ? "Uploading…" : survey ? "Replace survey" : "Upload"}
            </Button>
            {survey && <span className="block text-[11px] text-slate-400">Uploading a new file replaces the current survey.</span>}
          </div>

          {/* ── Sonar imagery: a display-only side-scan RGB backdrop (no datum/offset). ── */}
          <div className="border-t pt-2 min-w-0">
            <div className="text-xs font-medium text-slate-700 mb-1">Sonar imagery</div>
            {sonar && (
              <Card className="p-3 space-y-1 text-xs text-slate-600 mb-2 min-w-0">
                <div className="font-medium text-slate-800 break-words">{sonar.name || "Sonar mosaic"}</div>
                <div>SRID: {sonar.sourceSrid}</div>
                <Button size="sm" variant="secondary" onClick={() => void removeSonar()} className="text-xs mt-1 max-w-full whitespace-normal">
                  Remove sonar
                </Button>
              </Card>
            )}
            <div className="space-y-2 min-w-0">
              <label className="block min-w-0 text-xs text-slate-600">Sonar GeoTIFF (RGB)
                <input
                  type="file"
                  accept=".tif,.tiff,image/tiff"
                  className="w-full min-w-0 max-w-full text-xs mt-0.5"
                  onChange={(e) => setSonarFile(e.target.files?.[0] ?? null)}
                />
              </label>
              <label className="block min-w-0 text-xs text-slate-600">Name
                <input className="w-full min-w-0 border rounded-sm px-2 py-1 mt-0.5" value={sonarName} onChange={(e) => setSonarName(e.target.value)} />
              </label>
              <Button size="sm" onClick={() => void uploadSonar()} disabled={sonarUploading || sonarJob !== null} className="text-xs max-w-full whitespace-normal">
                {sonarUploading ? "Uploading…" : sonarJob ? "Ingesting…" : sonar ? "Replace sonar" : "Upload sonar"}
              </Button>
              {sonarJob && (
                <div className="text-[11px] text-slate-500" role="status" aria-live="polite">
                  {sonarJob.status === "pending"
                    ? "Queued for ingest…"
                    : sonarJob.windowsTotal > 0
                      ? `Ingesting tiles — ${sonarJob.windowsDone} of ${sonarJob.windowsTotal} windows`
                      : "Ingesting tiles…"}
                  <div className="mt-1 h-1.5 w-full overflow-hidden rounded-sm bg-slate-200">
                    <div
                      className="h-full bg-sky-500 transition-[width]"
                      style={{ width: `${sonarJob.windowsTotal > 0 ? Math.round((sonarJob.windowsDone / sonarJob.windowsTotal) * 100) : 5}%` }}
                    />
                  </div>
                  <span className="mt-0.5 block text-slate-400">You can leave this page — ingest continues in the background.</span>
                </div>
              )}
              {sonar && !sonarJob && <span className="block text-[11px] text-slate-400">Uploading a new file replaces the current sonar imagery.</span>}
            </div>
          </div>

          {/* GeoJSON display layers (display-only — not placement gates). */}
          <SurveyLayerControl
            label="Eelgrass beds"
            featureLabel="eelgrass"
            count={eelgrassCount}
            onUpload={(f) => uploadSurveyLayer("eelgrass", f, "eelgrass")}
            onRemove={() => void removeSurveyLayer("eelgrass", "eelgrass")}
          />
          <SurveyLayerControl
            label="Mooring blocks"
            featureLabel="mooring block"
            count={blockCount}
            onUpload={(f) => uploadSurveyLayer("mooring_block", f, "mooring block")}
            onRemove={() => void removeSurveyLayer("mooring_block", "mooring blocks")}
          />
          <div className="border-t pt-2 space-y-2 min-w-0">
            <div className="flex items-center justify-between gap-2">
              <span className="text-xs font-medium text-slate-700">Archived surveys &amp; layers</span>
              <button
                type="button"
                onClick={() => {
                  const next = !showSurveyArchive;
                  setShowSurveyArchive(next);
                  if (next) void loadSurveyArchive();
                }}
                className="text-xs text-slate-600 hover:underline shrink-0"
              >
                {showSurveyArchive ? "Hide archive" : "Show archive"}
              </button>
            </div>
            {showSurveyArchive && (
              <div className="space-y-2 text-xs text-slate-600">
                {archivedDepthSurveys.map((d) => (
                  <div key={d.id} className="flex items-center justify-between gap-2 rounded border border-slate-200 bg-slate-50 px-2 py-1.5">
                    <div className="min-w-0">
                      <div className="font-medium text-slate-800 truncate">{d.name || "Depth survey"}</div>
                      <div className="text-[11px] text-slate-500">
                        Depth · SRID {d.srid}{d.removedAt ? ` · Removed ${formatMoment(d.removedAt)}` : ""}
                      </div>
                    </div>
                    <button
                      type="button"
                      disabled={restoringSurveyKey === `depth:${d.id}`}
                      onClick={() => void restoreDepthSurvey(d.id)}
                      className="text-xs font-medium text-[#0D1B1E] hover:underline shrink-0 disabled:opacity-50"
                    >
                      {restoringSurveyKey === `depth:${d.id}` ? "Restoring…" : "Restore"}
                    </button>
                  </div>
                ))}
                {archivedSonarSurveys.map((s) => (
                  <div key={s.id} className="flex items-center justify-between gap-2 rounded border border-slate-200 bg-slate-50 px-2 py-1.5">
                    <div className="min-w-0">
                      <div className="font-medium text-slate-800 truncate">{s.name || "Sonar imagery"}</div>
                      <div className="text-[11px] text-slate-500">
                        Sonar · SRID {s.sourceSrid}{s.removedAt ? ` · Removed ${formatMoment(s.removedAt)}` : ""}
                      </div>
                    </div>
                    <button
                      type="button"
                      disabled={restoringSurveyKey === `sonar:${s.id}`}
                      onClick={() => void restoreSonarSurvey(s.id)}
                      className="text-xs font-medium text-[#0D1B1E] hover:underline shrink-0 disabled:opacity-50"
                    >
                      {restoringSurveyKey === `sonar:${s.id}` ? "Restoring…" : "Restore"}
                    </button>
                  </div>
                ))}
                {archivedSurveyLayers.map((l) => {
                  const key = `layer:${l.kind}:${l.removedAt}`;
                  const label = l.kind === "mooring_block" ? "Mooring blocks" : "Eelgrass beds";
                  return (
                    <div key={key} className="flex items-center justify-between gap-2 rounded border border-slate-200 bg-slate-50 px-2 py-1.5">
                      <div className="min-w-0">
                        <div className="font-medium text-slate-800 truncate">{label}</div>
                        <div className="text-[11px] text-slate-500">
                          {l.featureCount} feature{l.featureCount === 1 ? "" : "s"} · Removed {formatMoment(l.removedAt)}
                        </div>
                      </div>
                      <button
                        type="button"
                        disabled={restoringSurveyKey === key}
                        onClick={() => void restoreSurveyLayer(l)}
                        className="text-xs font-medium text-[#0D1B1E] hover:underline shrink-0 disabled:opacity-50"
                      >
                        {restoringSurveyKey === key ? "Restoring…" : "Restore"}
                      </button>
                    </div>
                  );
                })}
                {archivedDepthSurveys.length === 0 && archivedSonarSurveys.length === 0 && archivedSurveyLayers.length === 0 && (
                  <div className="text-[11px] text-slate-400">No archived surveys or layers.</div>
                )}
              </div>
            )}
          </div>
        </div>

        <div className="border-t pt-3 space-y-2 min-w-0">
          <div className="font-medium text-slate-700">Public harbor card</div>
          <label className="block text-xs text-slate-600">Short description
            <textarea
              rows={3}
              placeholder="Protected town harbor with visitor moorings."
              className={`w-full border ${fieldBorder(settingsErrors.errors.description)} rounded-sm px-2 py-1 mt-0.5`}
              value={description}
              onChange={(e) => {
                const val = e.target.value;
                setDescription(val);
                descriptionRef.current = val;
                if (runeLen(val) > MAX_DESCRIPTION_LEN) {
                  settingsErrors.setFieldError("description", "Enter at most 400 characters.");
                  return;
                }
                settingsErrors.clearField("description");
                settingsAutosave.schedule();
              }}
              onBlur={() => void settingsAutosave.flush()}
            />
            <FieldError msg={settingsErrors.errors.description} />
            <span className="block text-[11px] text-slate-400 mt-0.5">Shown on the public chart when someone selects this town.</span>
          </label>
          <label className="block text-xs text-slate-600">Season
            <input
              type="text"
              placeholder="Apr 15 – Nov 15"
              className={`w-full border ${fieldBorder(settingsErrors.errors.season)} rounded-sm px-2 py-1 mt-0.5`}
              value={season}
              onChange={(e) => {
                const val = e.target.value;
                setSeason(val);
                seasonRef.current = val;
                if (runeLen(val) > MAX_SEASON_LEN) {
                  settingsErrors.setFieldError("season", "Enter at most 120 characters.");
                  return;
                }
                settingsErrors.clearField("season");
                settingsAutosave.schedule();
              }}
              onBlur={() => void settingsAutosave.flush()}
            />
            <FieldError msg={settingsErrors.errors.season} />
          </label>
          <label className="block text-xs text-slate-600">Harbormaster VHF channel
            <input
              type="text"
              placeholder="12"
              className={`w-full border ${fieldBorder(settingsErrors.errors.vhfChannel)} rounded-sm px-2 py-1 mt-0.5`}
              value={vhfChannel}
              onChange={(e) => {
                const val = e.target.value;
                setVhfChannel(val);
                vhfChannelRef.current = val;
                if (runeLen(val) > MAX_VHF_LEN) {
                  settingsErrors.setFieldError("vhfChannel", "Enter at most 40 characters.");
                  return;
                }
                settingsErrors.clearField("vhfChannel");
                settingsAutosave.schedule();
              }}
              onBlur={() => void settingsAutosave.flush()}
            />
            <FieldError msg={settingsErrors.errors.vhfChannel} />
            <span className="block text-[11px] text-slate-400 mt-0.5">Shown on phone screens in the public harbor sheet.</span>
          </label>
          <label className="block text-xs text-slate-600">Swing allowance ({depthUnit})
            <input
              type="number"
              min={0}
              step={0.5}
              className={`w-full border ${fieldBorder(settingsErrors.errors.swingAllowance)} rounded-sm px-2 py-1 mt-0.5`}
              value={swingAllowance}
              onChange={(e) => {
                const val = e.target.value;
                setSwingAllowance(val);
                swingRef.current = val;
                if (!validateNonNegNumber(val, false)) {
                  settingsErrors.setFieldError("swingAllowance", "Enter a number that is 0 or more.");
                  return;
                }
                settingsErrors.clearField("swingAllowance");
                settingsAutosave.schedule();
              }}
              onBlur={() => void settingsAutosave.flush()}
            />
            <FieldError msg={settingsErrors.errors.swingAllowance} />
            <span className="block text-[11px] text-slate-400 mt-0.5">Rode/chain reach added to each boat's LOA to size its swing circle.</span>
          </label>
          <label className="block text-xs text-slate-600">Measurement units
            <select
              className="w-full border rounded-sm px-2 py-1 mt-0.5"
              value={depthUnit}
              onChange={(e) => handleDepthUnitChange(e.target.value === "m" ? "m" : "ft")}
            >
              <option value="ft">Feet</option>
              <option value="m">Meters</option>
            </select>
            <span className="block text-[11px] text-slate-400 mt-0.5">Feet or meters for all depths & distances shown across this municipality (feet by default).</span>
          </label>
          <label className="block text-xs text-slate-600">Keel clearance ({depthUnit})
            <input
              type="number"
              min={0}
              step={0.1}
              className={`w-full border ${fieldBorder(settingsErrors.errors.keelClearance)} rounded-sm px-2 py-1 mt-0.5`}
              value={keelClearance}
              onChange={(e) => {
                const val = e.target.value;
                setKeelClearance(val);
                keelRef.current = val;
                if (!validateNonNegNumber(val, false)) {
                  settingsErrors.setFieldError("keelClearance", "Enter a number that is 0 or more.");
                  return;
                }
                settingsErrors.clearField("keelClearance");
                settingsAutosave.schedule();
              }}
              onBlur={() => void settingsAutosave.flush()}
            />
            <FieldError msg={settingsErrors.errors.keelClearance} />
            <span className="block text-[11px] text-slate-400 mt-0.5">Under-keel safety margin added to a boat's draft for the too-shallow check.</span>
          </label>
          <div className="flex flex-wrap items-center gap-2">
            <SaveStatus status={settingsAutosave.status} error={settingsAutosave.error} onRetry={() => void settingsAutosave.retry()} />
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <Button type="button" size="sm" variant="secondary" disabled={savingStartView} onClick={() => void setMapStartView()} className="text-xs max-w-full whitespace-normal text-left">
              {savingStartView ? "Updating…" : "Set map start view"}
            </Button>
          </div>
        </div>

        {/* A full archive is a request to PierKeeper administration (#26). The request has no
            workflow yet, so the button has no action. */}
        <section aria-labelledby="data-archive" className="border-t pt-3 space-y-2 min-w-0">
          <h2 id="data-archive" className="font-medium text-slate-700">Full data archive</h2>
          <p className="text-xs text-slate-600">
            To get a copy of all your data in one archive, ask PierKeeper administration. To get one list as a CSV file, use Export on that list.
          </p>
          <Button type="button" size="sm" variant="secondary" className="text-xs max-w-full whitespace-normal">
            Contact PierKeeper administration
          </Button>
        </section>
      </aside>
      {restoreConflict && (
        <RestoreConflictDialog
          itemType={
            restoreConflict.kind === "harbor"
              ? "harbor"
              : restoreConflict.kind === "restricted"
                ? "restricted area"
                : restoreConflict.kind === "mooring-field"
                  ? "mooring field"
                  : "mooring"
          }
          fieldLabel={restoreConflict.kind === "mooring" ? "Label" : "Name"}
          conflict={restoreConflict}
          onRestore={(id, newValue) =>
            restoreSpatialItem(restoreConflict.kind, id, restoreConflict.currentValue, newValue)
          }
          onClose={() => setRestoreConflict(null)}
        />
      )}
    </div>
  );
}

// SurveyLayerControl is one GeoJSON display-layer uploader (eelgrass / mooring blocks):
// a file picker that reads + imports the FeatureCollection, plus a Remove button + the
// current feature count when a layer is present. Mirrors the bathymetry sub-form's styling.
// While an import is in flight it disables the file input + shows an "Importing…"
// affordance (the GeoJSON parse + POST), so the control never looks frozen.
function SurveyLayerControl({ label, featureLabel, count, onUpload, onRemove }: {
  label: string;
  featureLabel: string;
  count: number | null;
  onUpload: (file: File) => Promise<void>;
  onRemove: () => void;
}) {
  const [busy, setBusy] = useState(false);
  return (
    <div className="border-t pt-2 space-y-1 min-w-0">
      <div className="flex flex-wrap justify-between items-center gap-2">
        <div className="text-xs font-medium text-slate-700 min-w-0">{label}</div>
        {count != null && !busy && (
          <button onClick={onRemove} className="text-[11px] text-red-600 hover:underline shrink-0">Remove</button>
        )}
      </div>
      {count != null && (
        <div className="text-[11px] text-slate-500">{count} {featureLabel} feature{count === 1 ? "" : "s"} imported.</div>
      )}
      <label className="block min-w-0 text-xs text-slate-600">{label} GeoJSON
        <input
          type="file"
          disabled={busy}
          accept=".geojson,.json,application/geo+json,application/json"
          className="w-full min-w-0 max-w-full text-xs mt-0.5 disabled:opacity-50"
          onChange={(e) => {
            const f = e.target.files?.[0];
            e.target.value = ""; // allow re-selecting the same file
            if (!f) return;
            setBusy(true);
            void onUpload(f).finally(() => setBusy(false));
          }}
        />
      </label>
      {busy && <div className="text-[11px] text-slate-500">Importing…</div>}
    </div>
  );
}

type Feat = { properties?: Record<string, unknown>; geometry?: { type: string; coordinates: unknown } };
function featuresOf(fc: unknown): Feat[] {
  return ((fc as { features?: Feat[] })?.features) ?? [];
}

function ArchivedSpatialList({
  title,
  ariaLabel,
  items,
}: {
  title: string;
  ariaLabel: string;
  items: { id: string; label: string; removedAt?: string | null; onRestore: () => void }[];
}) {
  return (
    <div>
      <div className="font-medium text-slate-700 mb-1">{title}</div>
      <ul className="space-y-1.5" aria-label={ariaLabel}>
        {items.map((item) => (
          <li key={item.id} className="flex items-center justify-between gap-2">
            <div className="flex-1 min-w-0">
              <div className="truncate text-slate-700">{item.label}</div>
              {item.removedAt && (
                <div className="text-[11px] text-slate-400">Removed {formatMoment(item.removedAt)}</div>
              )}
            </div>
            <Button type="button" size="sm" variant="secondary" onClick={item.onRestore} className="text-xs shrink-0">
              Restore
            </Button>
          </li>
        ))}
        {items.length === 0 && <li className="text-slate-400 text-xs">none archived</li>}
      </ul>
    </div>
  );
}

// FeatureList renders a read-only list of features (name as text). "edit" opens the
// pinned edit panel (where the name + shape are changed together); "delete" removes it.
// `editColor` tints the edit link to match the feature type, echoing the panel's accent.
function FeatureList({ title, items, nameKey, editColor, detailsHref, renderBadge, onEdit, onDelete }: {
  title: string;
  items: Feat[];
  nameKey?: "name" | "label";
  editColor?: string;
  detailsHref?: (id: string) => string;
  renderBadge?: (f: Feat) => ReactNode;
  onEdit?: (id: string) => void;
  onDelete: (id: string) => void;
}) {
  return (
    <div className="border-t pt-3">
      <div className="font-medium text-slate-700 mb-1">{title}</div>
      <ul className="space-y-1">
        {items.map((f, i) => {
          const id = String(f.properties?.id ?? "");
          const name = String((nameKey && f.properties?.[nameKey]) || f.properties?.label || f.properties?.name || (id ? `Untitled (${id.slice(0, 8)})` : "Untitled"));
          const badge = renderBadge ? renderBadge(f) : null;
          return (
            <li key={id || i} className="flex justify-between items-center gap-2">
              <span className="flex flex-1 min-w-0 items-center gap-1.5">
                <span className="truncate text-slate-700">{name}</span>
                {badge}
              </span>
              <span className="flex gap-2 text-xs shrink-0">
                {id && detailsHref && <Link to={detailsHref(id)} className="text-slate-600 hover:underline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-slate-500 rounded-xs">Details</Link>}
                {id && onEdit && <button onClick={() => onEdit(id)} className="hover:underline" style={editColor ? { color: editColor } : undefined}>edit</button>}
                {id && <button onClick={() => onDelete(id)} className="text-red-600 hover:underline">delete</button>}
              </span>
            </li>
          );
        })}
        {items.length === 0 && <li className="text-slate-400 text-xs">none yet</li>}
      </ul>
    </div>
  );
}

function MooringValidationStatus({
  radiusM,
  validation,
  depthUnit,
}: {
  radiusM: number | null;
  validation: MooringValidationPreview | null;
  depthUnit: DepthUnit;
}) {
  const reasons = validation?.reasons ?? [];
  const hasOverlap = reasons.includes("too_close_to_mooring");
  const isTooShallow = reasons.includes("too_shallow");
  const inRestricted = reasons.includes("in_restricted_area");
  const outsideField = reasons.includes("outside_mooring_field");
  const hasHazard = hasOverlap || isTooShallow || inRestricted;

  const boxClass = hasHazard
    ? "border-red-200 bg-red-50 text-red-800"
    : validation
      ? "border-emerald-200 bg-emerald-50 text-emerald-800"
      : "border-slate-200 bg-slate-50 text-slate-700";

  return (
    <div role="status" className={`min-w-0 break-words rounded-sm border p-2 text-xs space-y-1 ${boxClass}`}>
      {radiusM != null && radiusM > 0 && (
        <div className="font-medium">Swing circle radius: {formatDepth(radiusM, depthUnit)}</div>
      )}
      {hasOverlap && <div>Overlaps a neighboring mooring swing circle.</div>}
      {isTooShallow && (
        <div>
          Too shallow for this boat.
          {validation?.minDepthM != null && (
            <span> Shallowest depth: {formatDepth(validation.minDepthM, depthUnit)}.</span>
          )}
        </div>
      )}
      {inRestricted && <div>Swing circle reaches a restricted area.</div>}
      {outsideField && <div className="text-slate-600">Outside mooring fields.</div>}
      {validation && !hasHazard && (
        <div>
          Clear of neighboring moorings and shallow water.
          {validation.minDepthM != null && (
            <span> Shallowest depth: {formatDepth(validation.minDepthM, depthUnit)}.</span>
          )}
        </div>
      )}
    </div>
  );
}
