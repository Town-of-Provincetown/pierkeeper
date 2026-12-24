import { useCallback, useEffect, useRef, useState } from "react";
import { Link, useNavigate, useParams } from "react-router";
import { usePageTitle } from "../usePageTitle";
import { api, csrfToken_ } from "../auth/csrf";
import { useFlash } from "../flash/FlashProvider";
import { apiUrl } from "../lib/appBase";
import { serverField, serverMessage } from "../lib/apiCall";
import { depthUnitOf } from "../lib/depthUnits";
import { formatMoment } from "../lib/format";
import { FieldError, fieldBorder, useFormErrors } from "../lib/formErrors";
import { useAutosave } from "../lib/useAutosave";
import { PATON_CHECK_STATUSES, PATON_STATUS_MARKERS, patonIsAlertStatus, patonStatusLabel, type PatonCheckStatus } from "../map/featureStyles";
import { HarborMap } from "../map/HarborMap";
import { useMapData } from "../map/useMapData";
import { useTenant } from "../tenant/TenantThemeProvider";
import { DetailGrid, DetailItem } from "../ui/DetailGrid";
import { Dialog } from "../ui/Dialog";
import { PageShell } from "../ui/PageShell";
import { SaveStatus } from "../ui/SaveStatus";
import {
  PatonFieldsGrid,
  PatonStatusBadge,
  formatDMS,
  formatPatonDistance,
  patonToFormValues,
  type PatonCheck,
  type PatonCheckPhoto,
  type PatonDetail,
  type PatonFormValues,
} from "./shared";
import { MentionText } from "../ui/MentionText";
import { StaffTextarea } from "../ui/StaffTextarea";

function toLocalDateTimeInput(d: Date): string {
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

export default function AdminPatonDetail() {
  usePageTitle("Private aids to navigation");
  const { id } = useParams<{ id: string }>();
  const navigate = useNavigate();
  const flash = useFlash();
  const tenant = useTenant();
  const brand = tenant?.theme.primaryColor ?? "#0f172a";
  const { data: mapData, refetch: refetchMap } = useMapData();
  const unit = depthUnitOf(mapData?.settings.depthUnit);

  const [detail, setDetail] = useState<PatonDetail | null>(null);
  const [loading, setLoading] = useState(true);
  const [notFound, setNotFound] = useState(false);
  const [loadError, setLoadError] = useState<string | null>(null);

  // Station edit panel state (autosave + SaveStatus).
  const [editing, setEditing] = useState(false);
  const [editForm, setEditForm] = useState<PatonFormValues>({
    aidName: "",
    llnrOrLocalId: "",
    waterway: "",
    structureType: "",
    colorAndDaymark: "",
    characteristicOrSignal: "",
    seasonalDates: "",
    ownerContact: "",
  });
  const [editLat, setEditLat] = useState("");
  const [editLng, setEditLng] = useState("");
  const editFormRef = useRef(editForm);
  editFormRef.current = editForm;
  const editLatRef = useRef(editLat);
  editLatRef.current = editLat;
  const editLngRef = useRef(editLng);
  editLngRef.current = editLng;
  const editErrors = useFormErrors();

  // Mobile field check form state.
  const [obsLat, setObsLat] = useState("");
  const [obsLng, setObsLng] = useState("");
  const [gpsStatus, setGpsStatus] = useState<string | null>(null);
  const [locating, setLocating] = useState(false);
  const [checkedAt, setCheckedAt] = useState(() => toLocalDateTimeInput(new Date()));
  const [checkStatus, setCheckStatus] = useState<PatonCheckStatus>("on_station");
  const [notes, setNotes] = useState("");
  const [photoFiles, setPhotoFiles] = useState<{ file: File; previewUrl: string }[]>([]);
  const [photoCaption, setPhotoCaption] = useState("");
  const [pendingPhotoCheckId, setPendingPhotoCheckId] = useState<string | null>(null);
  const [submittingCheck, setSubmittingCheck] = useState(false);
  const [lastRecordedCheck, setLastRecordedCheck] = useState<PatonCheck | null>(null);
  const checkErrors = useFormErrors();

  // Photo lightbox modal state.
  const [viewerPhoto, setViewerPhoto] = useState<PatonCheckPhoto | null>(null);
  const [showArchivedPhotos, setShowArchivedPhotos] = useState(false);
  const [archivedPhotos, setArchivedPhotos] = useState<PatonCheckPhoto[]>([]);
  const [archivedPhotosLoading, setArchivedPhotosLoading] = useState(false);
  const [restoringPhotoId, setRestoringPhotoId] = useState<string | null>(null);

  const loadDetail = useCallback(async () => {
    if (!id) return;
    setLoading(true);
    setNotFound(false);
    setLoadError(null);
    const { data, response, error } = await api.GET("/admin/patons/{id}", {
      params: { path: { id } },
    });
    if (response.status === 404) {
      setNotFound(true);
      setLoading(false);
      return;
    }
    if (!response.ok || !data) {
      setLoadError(serverMessage(error) ?? "Could not load PATON details.");
      setLoading(false);
      return;
    }
    setDetail(data);
    const fv = patonToFormValues(data.paton);
    setEditForm(fv);
    editFormRef.current = fv;
    const latStr = data.paton.permittedLat.toFixed(6);
    const lngStr = data.paton.permittedLng.toFixed(6);
    setEditLat(latStr);
    setEditLng(lngStr);
    editLatRef.current = latStr;
    editLngRef.current = lngStr;
    setLoading(false);
  }, [id]);

  useEffect(() => {
    void loadDetail();
  }, [loadDetail]);

  const loadArchivedPhotos = useCallback(async () => {
    if (!id) return;
    setArchivedPhotosLoading(true);
    const { data, response, error } = await api.GET("/admin/patons/{id}/photos", {
      params: { path: { id }, query: { archived: true } },
    });
    setArchivedPhotosLoading(false);
    if (!response.ok || !data) {
      flash.error(serverMessage(error) ?? "Could not load archived photos.");
      setArchivedPhotos([]);
      return;
    }
    setArchivedPhotos(data);
  }, [id, flash]);

  const validateStationEdit = useCallback((): boolean => {
    const f = editFormRef.current;
    if (!f.aidName.trim()) {
      editErrors.setFieldError("aidName", "Enter an aid name.");
      return false;
    }
    const lat = Number(editLatRef.current);
    const lng = Number(editLngRef.current);
    if (!editLatRef.current.trim() || !editLngRef.current.trim() || !Number.isFinite(lat) || !Number.isFinite(lng) || lat < -90 || lat > 90 || lng < -180 || lng > 180) {
      editErrors.setFieldError("permittedPoint", "Enter valid latitude and longitude coordinates.");
      return false;
    }
    return true;
  }, [editErrors]);

  const saveStationEdit = useCallback(async () => {
    if (!id) return { ok: false, error: "Missing PATON id." };
    const lat = Number(editLatRef.current);
    const lng = Number(editLngRef.current);
    const { data, response, error } = await api.PUT("/admin/patons/{id}", {
      params: { path: { id } },
      body: {
        ...editFormRef.current,
        permittedPoint: { type: "Point", coordinates: [lng, lat] },
      },
    });
    if (!response.ok || !data) {
      const msg = serverMessage(error) ?? "Could not save PATON changes.";
      const field = serverField(error);
      if (field) editErrors.setFieldError(field, msg);
      return { ok: false, error: msg };
    }
    editErrors.clearAll();
    setDetail((prev) => (prev ? { ...prev, paton: data } : prev));
    void refetchMap();
    return { ok: true };
  }, [id, editErrors, refetchMap]);

  const stationAutosave = useAutosave({
    save: saveStationEdit,
    validate: validateStationEdit,
  });

  function useCurrentGPS() {
    if (!("geolocation" in navigator)) {
      setGpsStatus("GPS geolocation is not available in this browser.");
      return;
    }
    setLocating(true);
    setGpsStatus("Reading current GPS position…");
    navigator.geolocation.getCurrentPosition(
      (pos) => {
        setObsLat(pos.coords.latitude.toFixed(6));
        setObsLng(pos.coords.longitude.toFixed(6));
        checkErrors.clearField("observedPoint");
        setGpsStatus(`GPS captured (±${Math.round(pos.coords.accuracy)} m).`);
        setLocating(false);
      },
      (err) => {
        setGpsStatus(err.message || "Could not read GPS location.");
        setLocating(false);
      },
      { enableHighAccuracy: true, timeout: 10000 },
    );
  }

  function handleSelectPhotos(files: FileList | null) {
    if (!files) return;
    checkErrors.clearField("file");
    checkErrors.clearField("caption");
    const next: { file: File; previewUrl: string }[] = [];
    for (const file of Array.from(files)) {
      const previewUrl = typeof URL.createObjectURL === "function" ? URL.createObjectURL(file) : "";
      next.push({ file, previewUrl });
    }
    setPhotoFiles((prev) => [...prev, ...next]);
  }

  function removeSelectedPhoto(idx: number) {
    checkErrors.clearField("file");
    checkErrors.clearField("caption");
    setPhotoFiles((prev) => {
      const target = prev[idx];
      if (target?.previewUrl && typeof URL.revokeObjectURL === "function") {
        URL.revokeObjectURL(target.previewUrl);
      }
      if (prev.length <= 1) setPendingPhotoCheckId(null);
      return prev.filter((_, i) => i !== idx);
    });
  }

  async function uploadPhotosToCheck(
    checkId: string,
    items: { file: File; previewUrl: string }[],
  ): Promise<{
    uploaded: PatonCheckPhoto[];
    failed: { file: File; previewUrl: string }[];
    errMsg: string | null;
    errField: string | null;
  }> {
    const uploaded: PatonCheckPhoto[] = [];
    const failed: { file: File; previewUrl: string }[] = [];
    let errMsg: string | null = null;
    let errField: string | null = null;
    for (const item of items) {
      const fd = new FormData();
      if (photoCaption.trim()) fd.append("caption", photoCaption.trim());
      fd.append("file", item.file);
      const upRes = await fetch(apiUrl(`/admin/patons/${id}/checks/${checkId}/photos`), {
        method: "POST",
        credentials: "include",
        headers: { "X-CSRF-Token": await csrfToken_() },
        body: fd,
      });
      if (upRes.ok) {
        uploaded.push((await upRes.json()) as PatonCheckPhoto);
        if (item.previewUrl && typeof URL.revokeObjectURL === "function") URL.revokeObjectURL(item.previewUrl);
      } else {
        failed.push(item);
        const body: unknown = await upRes.json().catch(() => null);
        const msg = serverMessage(body);
        const fld = serverField(body);
        if (msg && !errMsg) errMsg = msg;
        if (fld && !errField) errField = fld;
      }
    }
    return { uploaded, failed, errMsg, errField };
  }

  async function handleRetryPhotos() {
    if (!id || !pendingPhotoCheckId || photoFiles.length === 0) return;
    checkErrors.clearField("file");
    checkErrors.clearField("caption");
    setSubmittingCheck(true);
    try {
      const res = await uploadPhotosToCheck(pendingPhotoCheckId, photoFiles);
      if (res.failed.length > 0) {
        setPhotoFiles(res.failed);
        const msg = res.errMsg ?? "One or more photos failed to upload.";
        checkErrors.setFieldError(res.errField ?? "file", msg);
        flash.error(msg);
      } else {
        setPhotoFiles([]);
        setPhotoCaption("");
        setPendingPhotoCheckId(null);
        flash.success("Uploaded verification photos.");
      }
      await loadDetail();
    } finally {
      setSubmittingCheck(false);
    }
  }

  async function handleRecordCheck(e: React.FormEvent) {
    e.preventDefault();
    if (!id || !detail) return;
    checkErrors.clearAll();

    const lat = Number(obsLat);
    const lng = Number(obsLng);
    if (
      !obsLat.trim() ||
      !obsLng.trim() ||
      !Number.isFinite(lat) ||
      !Number.isFinite(lng) ||
      lat < -90 ||
      lat > 90 ||
      lng < -180 ||
      lng > 180
    ) {
      checkErrors.setFieldError("observedPoint", "Enter valid observed GPS latitude and longitude.");
      return;
    }
    let isoCheckedAt: string;
    if (checkedAt.trim()) {
      const parsed = new Date(checkedAt);
      if (Number.isNaN(parsed.getTime())) {
        checkErrors.setFieldError("checkedAt", "Enter a valid check date and time.");
        return;
      }
      isoCheckedAt = parsed.toISOString();
    } else {
      isoCheckedAt = new Date().toISOString();
    }

    setSubmittingCheck(true);
    try {
      const { data: chk, response, error } = await api.POST("/admin/patons/{id}/checks", {
        params: { path: { id } },
        body: {
          observedPoint: { type: "Point", coordinates: [lng, lat] },
          checkedAt: isoCheckedAt,
          status: checkStatus,
          notes: notes.trim(),
        },
      });
      if (!response.ok || !chk) {
        const msg = serverMessage(error) ?? "Could not record field check.";
        const field = serverField(error);
        if (field) {
          checkErrors.setFieldError(field, msg);
        }
        flash.error(msg);
        return;
      }

      const photoOutcome = photoFiles.length > 0
        ? await uploadPhotosToCheck(chk.id, photoFiles)
        : { uploaded: [], failed: [], errMsg: null, errField: null };

      const completeCheck: PatonCheck = {
        ...chk,
        photos: [...(chk.photos ?? []), ...photoOutcome.uploaded],
      };
      setLastRecordedCheck(completeCheck);
      setNotes("");
      setCheckedAt(toLocalDateTimeInput(new Date()));

      if (photoOutcome.failed.length > 0) {
        setPhotoFiles(photoOutcome.failed);
        setPendingPhotoCheckId(chk.id);
        const msg = photoOutcome.errMsg ?? "Field check recorded, but one or more photos failed to upload.";
        checkErrors.setFieldError(photoOutcome.errField ?? "file", msg);
        flash.error(msg);
      } else {
        setPhotoFiles([]);
        setPhotoCaption("");
        setPendingPhotoCheckId(null);
        flash.success(`Field check recorded (${formatPatonDistance(completeCheck.distanceM, unit)} from permitted station).`);
      }
      await loadDetail();
      void refetchMap();
    } finally {
      setSubmittingCheck(false);
    }
  }

  async function handleDeletePaton() {
    if (!id) return;
    const { response } = await api.DELETE("/admin/patons/{id}", {
      params: { path: { id } },
    });
    if (!response.ok) {
      flash.error("Could not delete PATON.");
      return;
    }
    flash.success("Deleted PATON.");
    void refetchMap();
    navigate("/console/patons");
  }

  async function handleDeletePhoto(checkId: string, photoId: string) {
    if (!id) return;
    const { response } = await api.DELETE("/admin/patons/{id}/checks/{checkId}/photos/{photoId}", {
      params: { path: { id, checkId, photoId } },
    });
    if (!response.ok) {
      flash.error("Could not delete photo.");
      return;
    }
    flash.success("Removed verification photo.");
    await loadDetail();
    if (showArchivedPhotos) {
      await loadArchivedPhotos();
    }
  }

  async function handleRestorePhoto(ph: PatonCheckPhoto) {
    if (!id) return;
    setRestoringPhotoId(ph.id);
    try {
      const { response, error } = await api.POST(
        "/admin/patons/{id}/checks/{checkId}/photos/{photoId}/restore",
        { params: { path: { id, checkId: ph.checkId, photoId: ph.id } } },
      );
      if (!response.ok) {
        flash.error(serverMessage(error) ?? "Could not restore photo.");
        return;
      }
      flash.success("Restored verification photo.");
      await Promise.all([loadDetail(), loadArchivedPhotos()]);
    } finally {
      setRestoringPhotoId(null);
    }
  }

  const p = detail?.paton;

  return (
    <div className="tideline-surface tideline-type min-h-full">
      <PageShell
        title={p ? p.aidName : "Private aid to navigation"}
        subtitle={p?.waterway || undefined}
        breadcrumb={{
          parent: { to: "/console/patons", label: "PATONs" },
          current: p ? p.aidName : notFound ? "PATON not found" : "PATON",
          loading: loading && !p,
        }}
        maxWidth="max-w-4xl"
        actions={
          p && (
            <div className="flex flex-wrap items-center gap-2">
              <Link
                to={`/console/patons/${p.id}/cg-2554`}
                className="inline-flex min-h-10 items-center rounded-lg bg-[#0D1B1E] px-3 py-2 text-xs font-semibold text-[#FBFCFB] hover:bg-[#3F5157]"
              >
                CG-2554 report
              </Link>
              <Link
                to="/console/harbor"
                className="inline-flex min-h-10 items-center rounded-lg border border-[#D9E0E0] bg-[#FBFCFB] px-3 py-2 text-xs font-medium text-[#0D1B1E] hover:bg-[#EDF0EF]"
              >
                Harbor map
              </Link>
            </div>
          )
        }
      >
        {loading && (
          <div className="rounded-xl border border-[#D9E0E0] bg-[#FBFCFB] p-6 text-sm text-[#5F7075]">
            Loading PATON station…
          </div>
        )}

        {notFound && !loading && (
          <div className="rounded-xl border border-[#D9E0E0] bg-[#FBFCFB] p-6 text-sm text-[#3F5157]">
            We did not find that PATON.
          </div>
        )}

        {loadError && !loading && (
          <div role="alert" className="rounded-xl border border-red-300 bg-red-50 p-4 text-sm text-red-800">
            {loadError}
          </div>
        )}

        {p && detail && !loading && (
          <div className="space-y-6">
            {/* Status header strip */}
            <div className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-[#D9E0E0] bg-[#FBFCFB] p-4">
              <div className="flex flex-wrap items-center gap-2.5">
                <PatonStatusBadge status={p.latestStatus} />
                {p.llnrOrLocalId && <span className="text-sm font-medium text-[#3F5157] tideline-mono">{p.llnrOrLocalId}</span>}
                {p.latestCheckedAt && (
                  <span className="text-xs text-[#5F7075] tideline-tabular">
                    Last checked {formatMoment(p.latestCheckedAt)}
                    {p.latestDistanceM != null ? ` · Offset ${formatPatonDistance(p.latestDistanceM, unit)}` : ""}
                  </span>
                )}
              </div>
              <div className="flex items-center gap-2">
                <button
                  type="button"
                  onClick={() => {
                    editErrors.clearAll();
                    setEditing((v) => !v);
                  }}
                  className="min-h-10 rounded-lg border border-[#D9E0E0] bg-[#FBFCFB] px-3 py-1.5 text-xs font-medium text-[#0D1B1E] hover:bg-[#EDF0EF]"
                >
                  {editing ? "Close editor" : "Edit station details"}
                </button>
                <button
                  type="button"
                  onClick={() => void handleDeletePaton()}
                  className="min-h-10 rounded-lg border border-red-200 bg-[#FBFCFB] px-3 py-1.5 text-xs font-medium text-red-700 hover:bg-red-50"
                >
                  Delete
                </button>
              </div>
            </div>

            {/* Station edit panel (autosaves) */}
            {editing && (
              <div className="rounded-xl border border-[#D9E0E0] bg-[#FBFCFB] p-4 space-y-4">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div className="text-sm font-semibold text-[#0D1B1E]">Edit permitted CG-2554 station</div>
                  <SaveStatus status={stationAutosave.status} error={stationAutosave.error} onRetry={() => void stationAutosave.retry()} />
                </div>
                <PatonFieldsGrid
                  values={editForm}
                  onChange={(next) => {
                    setEditForm(next);
                    editFormRef.current = next;
                    editErrors.clearField("aidName");
                    stationAutosave.schedule();
                  }}
                  onBlur={() => void stationAutosave.flush()}
                  errors={editErrors.errors}
                  idPrefix="edit-paton"
                />
                <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                  <label className="block text-xs font-medium text-[#3F5157]" htmlFor="edit-paton-lat">
                    Permitted latitude
                    <input
                      id="edit-paton-lat"
                      type="number"
                      step="any"
                      className={`mt-1 w-full rounded-lg border ${fieldBorder(editErrors.errors.permittedPoint)} bg-[#FBFCFB] px-3 py-2 text-sm tideline-mono`}
                      value={editLat}
                      onChange={(e) => {
                        setEditLat(e.target.value);
                        editLatRef.current = e.target.value;
                        editErrors.clearField("permittedPoint");
                        stationAutosave.schedule();
                      }}
                      onBlur={() => void stationAutosave.flush()}
                    />
                  </label>
                  <label className="block text-xs font-medium text-[#3F5157]" htmlFor="edit-paton-lng">
                    Permitted longitude
                    <input
                      id="edit-paton-lng"
                      type="number"
                      step="any"
                      className={`mt-1 w-full rounded-lg border ${fieldBorder(editErrors.errors.permittedPoint)} bg-[#FBFCFB] px-3 py-2 text-sm tideline-mono`}
                      value={editLng}
                      onChange={(e) => {
                        setEditLng(e.target.value);
                        editLngRef.current = e.target.value;
                        editErrors.clearField("permittedPoint");
                        stationAutosave.schedule();
                      }}
                      onBlur={() => void stationAutosave.flush()}
                    />
                  </label>
                </div>
                <FieldError msg={editErrors.errors.permittedPoint} />
                <div>
                  <button
                    type="button"
                    onClick={async () => {
                      if (await stationAutosave.flush()) setEditing(false);
                    }}
                    className="min-h-10 rounded-lg bg-[#0D1B1E] px-4 py-2 text-xs font-semibold text-[#FBFCFB] hover:bg-[#3F5157]"
                  >
                    Done
                  </button>
                </div>
              </div>
            )}

            {/* Mobile-first 390px dock-readable Field Check workflow */}
            <form
              onSubmit={(e) => void handleRecordCheck(e)}
              className="rounded-xl border border-[#D9E0E0] bg-[#FBFCFB] p-4 sm:p-5 space-y-4"
            >
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div>
                  <h2 className="text-base font-semibold text-[#0D1B1E]">Log field check</h2>
                  <p className="text-xs text-[#5F7075]">
                    Field checks measure offset from the permitted station and never move the permitted coordinates.
                  </p>
                </div>
                <button
                  type="button"
                  onClick={useCurrentGPS}
                  disabled={locating}
                  className="inline-flex min-h-11 w-full items-center justify-center rounded-lg border border-[#0D1B1E] bg-[#FBFCFB] px-4 py-2 text-sm font-semibold text-[#0D1B1E] hover:bg-[#EDF0EF] disabled:opacity-50 sm:w-auto"
                >
                  {locating ? "Reading GPS…" : "Use current GPS"}
                </button>
              </div>
              {gpsStatus && (
                <div role="status" aria-live="polite" className="text-xs text-[#3F5157]">
                  {gpsStatus}
                </div>
              )}

              <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
                <label className="block text-xs font-medium text-[#3F5157]" htmlFor="check-obs-lat">
                  Observed latitude
                  <input
                    id="check-obs-lat"
                    type="number"
                    step="any"
                    placeholder={p.permittedLat.toFixed(6)}
                    className={`mt-1 min-h-11 w-full rounded-lg border ${fieldBorder(checkErrors.errors.observedPoint)} bg-[#FBFCFB] px-3 py-2 text-sm tideline-mono`}
                    value={obsLat}
                    onChange={(e) => {
                      setObsLat(e.target.value);
                      checkErrors.clearField("observedPoint");
                    }}
                  />
                </label>
                <label className="block text-xs font-medium text-[#3F5157]" htmlFor="check-obs-lng">
                  Observed longitude
                  <input
                    id="check-obs-lng"
                    type="number"
                    step="any"
                    placeholder={p.permittedLng.toFixed(6)}
                    className={`mt-1 min-h-11 w-full rounded-lg border ${fieldBorder(checkErrors.errors.observedPoint)} bg-[#FBFCFB] px-3 py-2 text-sm tideline-mono`}
                    value={obsLng}
                    onChange={(e) => {
                      setObsLng(e.target.value);
                      checkErrors.clearField("observedPoint");
                    }}
                  />
                </label>
                <div>
                  <label className="block text-xs font-medium text-[#3F5157]" htmlFor="check-checked-at">
                    Checked at
                    <input
                      id="check-checked-at"
                      type="datetime-local"
                      className={`mt-1 min-h-11 w-full rounded-lg border ${fieldBorder(checkErrors.errors.checkedAt)} bg-[#FBFCFB] px-3 py-2 text-sm tideline-tabular`}
                      value={checkedAt}
                      onChange={(e) => {
                        setCheckedAt(e.target.value);
                        checkErrors.clearField("checkedAt");
                      }}
                    />
                  </label>
                  <FieldError msg={checkErrors.errors.checkedAt} />
                </div>
              </div>
              <FieldError msg={checkErrors.errors.observedPoint} />

              <fieldset>
                <legend className="text-xs font-medium text-[#3F5157] mb-1.5">Station status</legend>
                <div className="grid grid-cols-2 gap-2 sm:grid-cols-4">
                  {PATON_CHECK_STATUSES.map((st) => {
                    const selected = checkStatus === st;
                    const alert = patonIsAlertStatus(st);
                    const glyph = PATON_STATUS_MARKERS[st].glyph;
                    return (
                      <button
                        key={st}
                        type="button"
                        aria-pressed={selected}
                        onClick={() => {
                          setCheckStatus(st);
                          checkErrors.clearField("status");
                        }}
                        className={`min-h-11 rounded-lg border px-3 py-2 text-sm font-semibold flex items-center justify-center gap-1.5 transition-colors ${
                          selected
                            ? alert
                              ? "border-[#C8197C] bg-[#C8197C] text-[#FBFCFB]"
                              : "border-[#0D1B1E] bg-[#0D1B1E] text-[#FBFCFB]"
                            : "border-[#D9E0E0] bg-[#FBFCFB] text-[#0D1B1E] hover:bg-[#EDF0EF]"
                        }`}
                      >
                        <span aria-hidden="true">{glyph}</span>
                        <span>{patonStatusLabel(st)}</span>
                      </button>
                    );
                  })}
                </div>
                <FieldError msg={checkErrors.errors.status} />
              </fieldset>

              <div>
                <label className="block text-xs font-medium text-[#3F5157]" htmlFor="check-notes">Notes</label>
                <StaffTextarea
                  id="check-notes"
                  rows={2}
                  placeholder="Condition of buoy, chain, light, or hardware"
                  className={`mt-1 w-full rounded-lg border ${fieldBorder(checkErrors.errors.notes)} bg-[#FBFCFB] px-3 py-2 text-sm`}
                  value={notes}
                  onValue={setNotes}
                />
                <FieldError msg={checkErrors.errors.notes} />
              </div>

              <div className="space-y-2">
                <label className="block text-xs font-medium text-[#3F5157]" htmlFor="check-photos">
                  Verification photos (JPEG, PNG, WebP)
                  <input
                    id="check-photos"
                    type="file"
                    accept="image/jpeg,image/png,image/webp"
                    multiple
                    className="mt-1 block w-full text-xs text-[#3F5157]"
                    onChange={(e) => {
                      handleSelectPhotos(e.target.files);
                      e.target.value = "";
                    }}
                  />
                </label>
                <FieldError msg={checkErrors.errors.file} />
                {photoFiles.length > 0 && (
                  <div className="space-y-2">
                    <div>
                      <label className="block text-xs font-medium text-[#3F5157]" htmlFor="check-photo-caption">
                        Photo caption (optional)
                        <input
                          id="check-photo-caption"
                          type="text"
                          placeholder="Daymark and lantern view"
                          className={`mt-1 w-full rounded-lg border ${fieldBorder(checkErrors.errors.caption)} bg-[#FBFCFB] px-3 py-1.5 text-sm`}
                          value={photoCaption}
                          onChange={(e) => {
                            setPhotoCaption(e.target.value);
                            checkErrors.clearField("caption");
                          }}
                        />
                      </label>
                      <FieldError msg={checkErrors.errors.caption} />
                    </div>
                    <div className="flex flex-wrap gap-2">
                      {photoFiles.map((item, idx) => (
                        <div key={`${item.file.name}-${idx}`} className="flex items-center gap-2 rounded-lg border border-[#D9E0E0] bg-[#F6F9F9] px-2.5 py-1.5 text-xs">
                          {item.previewUrl && (
                            <img src={item.previewUrl} alt={item.file.name} className="h-8 w-8 rounded object-cover" />
                          )}
                          <span className="max-w-36 truncate">{item.file.name}</span>
                          <button
                            type="button"
                            onClick={() => removeSelectedPhoto(idx)}
                            className="text-red-700 hover:underline"
                          >
                            Remove
                          </button>
                        </div>
                      ))}
                    </div>
                  </div>
                )}
              </div>

              <div className="flex flex-wrap items-center gap-2">
                <button
                  type="submit"
                  disabled={submittingCheck}
                  className="inline-flex min-h-12 w-full items-center justify-center rounded-lg bg-[#C8197C] px-5 py-2.5 text-sm font-semibold text-[#FBFCFB] hover:bg-[#A8146A] disabled:opacity-50 sm:w-auto"
                >
                  {submittingCheck ? "Recording…" : "Record field check"}
                </button>
                {pendingPhotoCheckId && photoFiles.length > 0 && (
                  <button
                    type="button"
                    disabled={submittingCheck}
                    onClick={() => void handleRetryPhotos()}
                    className="inline-flex min-h-12 w-full items-center justify-center rounded-lg border border-[#0D1B1E] bg-[#FBFCFB] px-4 py-2.5 text-sm font-semibold text-[#0D1B1E] hover:bg-[#EDF0EF] disabled:opacity-50 sm:w-auto"
                  >
                    Retry photo upload
                  </button>
                )}
              </div>

              {lastRecordedCheck && (
                <div role="status" className="rounded-lg border border-[#D9E0E0] bg-[#F6F9F9] p-3 text-xs text-[#0D1B1E] tideline-tabular">
                  Recorded <span className="font-semibold">{patonStatusLabel(lastRecordedCheck.status)}</span> check · Offset from permitted station:{" "}
                  <span className="font-semibold">{formatPatonDistance(lastRecordedCheck.distanceM, unit)}</span>
                </div>
              )}
            </form>

            {/* Core CG-2554 station facts */}
            <DetailGrid title="CG-2554 Station Record">
              <DetailItem label="Aid name">{p.aidName}</DetailItem>
              <DetailItem label="LLNR or local ID">
                <span className="tideline-mono">{p.llnrOrLocalId || "—"}</span>
              </DetailItem>
              <DetailItem label="Waterway">{p.waterway || "—"}</DetailItem>
              <DetailItem
                label="Permitted station (immutable during checks)"
                sub={<span className="tideline-mono text-xs">{p.permittedLat.toFixed(6)}, {p.permittedLng.toFixed(6)}</span>}
              >
                <span className="tideline-mono">{formatDMS(p.permittedLat, p.permittedLng)}</span>
              </DetailItem>
              <DetailItem label="Structure type">{p.structureType || "—"}</DetailItem>
              <DetailItem label="Color and daymark">{p.colorAndDaymark || "—"}</DetailItem>
              <DetailItem label="Characteristic or signal">{p.characteristicOrSignal || "—"}</DetailItem>
              <DetailItem label="Seasonal dates">{p.seasonalDates || "—"}</DetailItem>
              <DetailItem label="Owner / permittee contact" wide>{p.ownerContact || "—"}</DetailItem>
            </DetailGrid>

            {mapData && (
              <div className="space-y-1.5">
                <div className="text-xs font-medium uppercase tracking-wide text-[#5F7075]">Permitted station chart</div>
                <HarborMap
                  size="panel"
                  height={240}
                  data={mapData}
                  brand={brand}
                  focus={{ lng: p.permittedLng, lat: p.permittedLat }}
                  admin
                  label={`Chart location for ${p.aidName}`}
                />
              </div>
            )}

            {/* Field check history */}
            <section className="rounded-xl border border-[#D9E0E0] bg-[#FBFCFB] p-4 sm:p-5 space-y-3">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <h2 className="text-sm font-semibold uppercase tracking-wide text-[#5F7075]">
                  Field checks ({detail.checks.length})
                </h2>
                <button
                  type="button"
                  onClick={() => {
                    const next = !showArchivedPhotos;
                    setShowArchivedPhotos(next);
                    if (next) void loadArchivedPhotos();
                  }}
                  className="min-h-9 rounded-lg border border-[#D9E0E0] bg-[#FBFCFB] px-2.5 py-1 text-xs font-medium text-[#3F5157] hover:bg-[#EDF0EF]"
                >
                  {showArchivedPhotos ? "Hide archived photos" : "Archived photos"}
                </button>
              </div>
              {detail.checks.length === 0 ? (
                <p className="text-sm text-[#5F7075]">No field checks recorded yet.</p>
              ) : (
                <ul className="space-y-3">
                  {detail.checks.map((chk) => (
                    <li key={chk.id} className="rounded-lg border border-[#D9E0E0] bg-[#F6F9F9] p-3.5 space-y-2">
                      <div className="flex flex-wrap items-center justify-between gap-2">
                        <div className="flex flex-wrap items-center gap-2">
                          <PatonStatusBadge status={chk.status} />
                          <span className="text-xs font-medium text-[#0D1B1E] tideline-tabular">
                            Offset: {formatPatonDistance(chk.distanceM, unit)}
                          </span>
                        </div>
                        <span className="text-xs text-[#5F7075] tideline-tabular">{formatMoment(chk.checkedAt)}</span>
                      </div>
                      <div className="text-xs text-[#3F5157] tideline-mono">
                        Observed GPS: {chk.observedLat.toFixed(6)}, {chk.observedLng.toFixed(6)}
                        {chk.checkedByName ? ` · Checked by ${chk.checkedByName}` : ""}
                      </div>
                      {chk.notes && <p className="text-sm text-[#0D1B1E]"><MentionText text={chk.notes} /></p>}
                      {chk.photos.length > 0 && (
                        <div className="flex flex-wrap gap-2 pt-1">
                          {chk.photos.map((ph) => {
                            const thumbUrl = apiUrl(`/admin/patons/${p.id}/checks/${chk.id}/photos/${ph.id}/image?size=thumb`);
                            return (
                              <div key={ph.id} className="rounded-lg border border-[#D9E0E0] bg-[#FBFCFB] p-1.5 space-y-1">
                                <button
                                  type="button"
                                  onClick={() => setViewerPhoto(ph)}
                                  className="block focus:outline-none"
                                  aria-label={ph.caption || "Open verification photo"}
                                >
                                  <img
                                    src={thumbUrl}
                                    alt={ph.caption || "PATON verification photo"}
                                    className="h-20 w-24 rounded object-cover"
                                  />
                                </button>
                                <div className="flex items-center justify-between gap-2 text-[11px] text-[#5F7075]">
                                  <span className="max-w-16 truncate">{ph.caption || "Photo"}</span>
                                  <button
                                    type="button"
                                    onClick={() => void handleDeletePhoto(chk.id, ph.id)}
                                    className="text-red-700 hover:underline"
                                  >
                                    Delete
                                  </button>
                                </div>
                              </div>
                            );
                          })}
                        </div>
                      )}
                    </li>
                  ))}
                </ul>
              )}
              {showArchivedPhotos && (
                <div className="border-t border-[#D9E0E0] pt-3 space-y-2">
                  <h3 className="text-xs font-semibold uppercase tracking-wide text-[#5F7075]">
                    Archived verification photos
                  </h3>
                  {archivedPhotosLoading && (
                    <p className="text-xs text-[#5F7075]">Loading archived photos…</p>
                  )}
                  {!archivedPhotosLoading && archivedPhotos.length === 0 && (
                    <p className="text-xs text-[#5F7075]">No archived verification photos.</p>
                  )}
                  {!archivedPhotosLoading && archivedPhotos.length > 0 && (
                    <div className="flex flex-wrap gap-2">
                      {archivedPhotos.map((ph) => {
                        const thumbUrl = apiUrl(
                          `/admin/patons/${p.id}/checks/${ph.checkId}/photos/${ph.id}/image?size=thumb&archived=true`,
                        );
                        return (
                          <div
                            key={ph.id}
                            className="rounded-lg border border-[#D9E0E0] bg-[#F6F9F9] p-2 space-y-1.5"
                          >
                            <img
                              src={thumbUrl}
                              alt={ph.caption || "Archived PATON verification photo"}
                              className="h-20 w-24 rounded object-cover"
                            />
                            <div className="text-[11px] text-[#3F5157] max-w-28 truncate">
                              {ph.caption || "Photo"}
                            </div>
                            {ph.removedAt && (
                              <div className="text-[11px] text-[#5F7075] tideline-tabular">
                                Removed {formatMoment(ph.removedAt)}
                              </div>
                            )}
                            <button
                              type="button"
                              disabled={restoringPhotoId === ph.id}
                              onClick={() => void handleRestorePhoto(ph)}
                              className="w-full rounded border border-[#0D1B1E] bg-[#FBFCFB] px-2 py-1 text-xs font-medium text-[#0D1B1E] hover:bg-[#EDF0EF] disabled:opacity-50"
                            >
                              {restoringPhotoId === ph.id ? "Restoring…" : "Restore"}
                            </button>
                          </div>
                        );
                      })}
                    </div>
                  )}
                </div>
              )}
            </section>
          </div>
        )}

        {viewerPhoto && p && (
          <Dialog wide onClose={() => setViewerPhoto(null)} name={viewerPhoto.caption || "Verification photo"}>
            <div className="space-y-3">
              <img
                src={apiUrl(`/admin/patons/${p.id}/checks/${viewerPhoto.checkId}/photos/${viewerPhoto.id}/image`)}
                alt={viewerPhoto.caption || "PATON verification photo"}
                className="max-h-[70vh] w-full rounded-lg object-contain"
              />
              {viewerPhoto.caption && <p className="text-sm text-[#0D1B1E]">{viewerPhoto.caption}</p>}
            </div>
          </Dialog>
        )}
      </PageShell>
    </div>
  );
}
