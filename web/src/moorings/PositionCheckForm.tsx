import { useEffect, useRef, useState, type FormEvent } from "react";
import type { components } from "@harbor/core";
import { api } from "../auth/csrf";
import { useFlash } from "../flash/FlashProvider";
import { serverField, serverMessage } from "../lib/apiCall";
import { formatOffsetDistance, type DepthUnit } from "../lib/depthUnits";
import { FieldError, useFormErrors } from "../lib/formErrors";
import { FormShell } from "../ui/FormShell";
import { StaffTextarea } from "../ui/StaffTextarea";

type PositionCheck = components["schemas"]["PositionCheck"];
type PositionCheckSource = components["schemas"]["PositionCheckSource"];

const POSITION_SOURCES: readonly { value: PositionCheckSource; label: string }[] = [
  { value: "gps", label: "GPS" },
  { value: "survey", label: "Survey" },
  { value: "dive", label: "Dive" },
  { value: "manual", label: "Manual" },
  { value: "other", label: "Other" },
];

const FIELD_INPUT_IDS: Readonly<Record<string, string>> = {
  observedGeom: "position-check-lat",
  accuracyM: "position-check-accuracy",
  observedAt: "position-check-observed-at",
  source: "position-check-source",
  notes: "position-check-notes",
};

function toLocalDateTimeInput(d: Date): string {
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

export interface PositionCheckFormProps {
  mooringId: string;
  mooringLabel: string;
  permittedCoords?: { lng: number; lat: number } | null;
  unit: DepthUnit;
  embedded?: boolean;
  onRecorded: (check: PositionCheck) => void;
  onCancel?: () => void;
}

/**
 * Inline Tideline FormShell panel (Depth 2 Task) for recording an observed mooring position
 * without altering the permitted mooring coordinates.
 */
export function PositionCheckForm({
  mooringId,
  mooringLabel,
  permittedCoords,
  unit,
  embedded,
  onRecorded,
  onCancel,
}: PositionCheckFormProps) {
  const flash = useFlash();
  const fieldErrors = useFormErrors();
  const latInputRef = useRef<HTMLInputElement | null>(null);

  const [latDraft, setLatDraft] = useState("");
  const [lngDraft, setLngDraft] = useState("");
  const [accuracyDraft, setAccuracyDraft] = useState("");
  const [observedAtDraft, setObservedAtDraft] = useState(() => toLocalDateTimeInput(new Date()));
  const [sourceDraft, setSourceDraft] = useState<PositionCheckSource>("gps");
  const [notesDraft, setNotesDraft] = useState("");
  const [locating, setLocating] = useState(false);
  const [gpsStatus, setGpsStatus] = useState<string | null>(null);
  const [submitting, setSubmitting] = useState(false);
  const [submitError, setSubmitError] = useState<string | null>(null);

  useEffect(() => {
    latInputRef.current?.focus();
  }, []);

  function focusField(field: string) {
    const targetId = FIELD_INPUT_IDS[field];
    if (!targetId) return;
    const el = document.getElementById(targetId);
    el?.focus();
  }

  function handleUseCurrentGPS() {
    if (!("geolocation" in navigator)) {
      setGpsStatus("GPS geolocation is not available in this browser.");
      return;
    }
    setLocating(true);
    setGpsStatus("Reading current GPS position…");
    navigator.geolocation.getCurrentPosition(
      (pos) => {
        setLatDraft(pos.coords.latitude.toFixed(6));
        setLngDraft(pos.coords.longitude.toFixed(6));
        if (Number.isFinite(pos.coords.accuracy) && pos.coords.accuracy >= 0) {
          setAccuracyDraft(pos.coords.accuracy.toFixed(1));
          fieldErrors.clearField("accuracyM");
        }
        fieldErrors.clearField("observedGeom");
        setSubmitError(null);
        setGpsStatus(
          Number.isFinite(pos.coords.accuracy)
            ? `GPS captured (±${Math.round(pos.coords.accuracy)} m).`
            : "GPS coordinates captured.",
        );
        setLocating(false);
      },
      (err) => {
        setGpsStatus(err.message || "Could not read GPS location.");
        setLocating(false);
      },
      { enableHighAccuracy: true, timeout: 10000 },
    );
  }

  function handleUsePermittedCoords() {
    if (!permittedCoords) return;
    setLatDraft(permittedCoords.lat.toFixed(6));
    setLngDraft(permittedCoords.lng.toFixed(6));
    fieldErrors.clearField("observedGeom");
    setSubmitError(null);
  }

  async function handleSubmit(e?: FormEvent) {
    e?.preventDefault();
    if (submitting) return;
    fieldErrors.clearAll();
    setSubmitError(null);

    const latRaw = latDraft.trim();
    const lngRaw = lngDraft.trim();
    const lat = Number(latRaw);
    const lng = Number(lngRaw);

    let firstErrorField: string | null = null;
    if (
      !latRaw ||
      !lngRaw ||
      !Number.isFinite(lat) ||
      !Number.isFinite(lng) ||
      lat < -90 ||
      lat > 90 ||
      lng < -180 ||
      lng > 180
    ) {
      fieldErrors.setFieldError(
        "observedGeom",
        "Enter valid latitude (-90 to 90) and longitude (-180 to 180) coordinates.",
      );
      firstErrorField ??= "observedGeom";
    }

    const accRaw = accuracyDraft.trim();
    let accuracyM: number | null = null;
    if (accRaw !== "") {
      const parsedAcc = Number(accRaw);
      if (!Number.isFinite(parsedAcc) || parsedAcc < 0) {
        fieldErrors.setFieldError("accuracyM", "Enter zero or a positive number for GPS accuracy.");
        firstErrorField ??= "accuracyM";
      } else {
        accuracyM = parsedAcc;
      }
    }

    const obsRaw = observedAtDraft.trim();
    let observedAtISO = "";
    if (!obsRaw) {
      fieldErrors.setFieldError("observedAt", "Enter an observation date and time.");
      firstErrorField ??= "observedAt";
    } else {
      const parsedObs = new Date(obsRaw);
      if (Number.isNaN(parsedObs.getTime())) {
        fieldErrors.setFieldError("observedAt", "Enter a valid observation date and time.");
        firstErrorField ??= "observedAt";
      } else {
        observedAtISO = parsedObs.toISOString();
      }
    }

    if (firstErrorField) {
      focusField(firstErrorField);
      return;
    }

    setSubmitting(true);
    try {
      const res = await api.POST("/admin/moorings/{id}/position-checks", {
        params: { path: { id: mooringId } },
        body: {
          observedGeom: { type: "Point", coordinates: [lng, lat] },
          accuracyM,
          observedAt: observedAtISO,
          source: sourceDraft,
          notes: notesDraft.trim(),
        },
      });

      if (!res.response.ok || !res.data) {
        const msg = serverMessage(res.error) ?? "Could not record position check.";
        const field = serverField(res.error);
        if (field && Object.hasOwn(FIELD_INPUT_IDS, field)) {
          fieldErrors.setFieldError(field, msg);
          focusField(field);
        } else {
          setSubmitError(msg);
        }
        return;
      }

      const saved = res.data;
      flash.success(
        saved.offPosition
          ? `Recorded off-position check for ${mooringLabel} (${formatOffsetDistance(saved.distanceM, unit)}).`
          : `Recorded on-position check for ${mooringLabel} (${formatOffsetDistance(saved.distanceM, unit)}).`,
      );
      onRecorded(saved);
    } catch {
      setSubmitError("Could not record position check. Check your connection and try again.");
    } finally {
      setSubmitting(false);
    }
  }

  const inputClass = (hasErr: boolean, extra = "") =>
    [
      "mt-1 min-h-11 w-full rounded-lg border bg-tideline-paper px-3 py-2 text-sm text-tideline-abyss focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta disabled:opacity-50",
      hasErr ? "border-red-400" : "border-tideline-line",
      extra,
    ]
      .filter(Boolean)
      .join(" ");

  const geomError = fieldErrors.errors.observedGeom;

  return (
    <section
      aria-label="Record position check"
      className="tideline-glass-task rounded-xl border border-tideline-line p-4 sm:p-5"
    >
      <FormShell embedded={embedded} onSubmit={(e) => void handleSubmit(e)} className="space-y-4">
        <div className="flex flex-wrap items-start justify-between gap-3">
          <div className="space-y-1">
            <h3 className="text-sm font-semibold text-tideline-abyss">Record position check</h3>
            <p className="text-xs text-tideline-slate">
              Observed coordinates record an offset against tolerance and never move the permitted point.
            </p>
          </div>
          <div className="flex flex-wrap gap-2">
            <button
              type="button"
              disabled={locating || submitting}
              onClick={handleUseCurrentGPS}
              className="inline-flex min-h-11 items-center justify-center rounded-lg border border-tideline-line bg-tideline-paper px-3 py-2 text-xs font-medium text-tideline-abyss transition-colors hover:bg-tideline-fog focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta disabled:opacity-50 motion-reduce:transition-none"
            >
              {locating ? "Reading GPS…" : "Use current GPS"}
            </button>
            {permittedCoords && (
              <button
                type="button"
                disabled={submitting}
                onClick={handleUsePermittedCoords}
                className="inline-flex min-h-11 items-center justify-center rounded-lg border border-tideline-line bg-tideline-paper px-3 py-2 text-xs font-medium text-tideline-slate transition-colors hover:bg-tideline-fog hover:text-tideline-abyss focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta disabled:opacity-50 motion-reduce:transition-none"
              >
                Use permitted coordinates
              </button>
            )}
          </div>
        </div>

        {gpsStatus && (
          <p role="status" aria-live="polite" className="text-xs text-tideline-slate">
            {gpsStatus}
          </p>
        )}

        <div>
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <div>
              <label
                htmlFor="position-check-lat"
                className="block text-xs font-medium text-tideline-slate"
              >
                Observed latitude
              </label>
              <input
                ref={latInputRef}
                id="position-check-lat"
                type="text"
                inputMode="decimal"
                placeholder={permittedCoords ? permittedCoords.lat.toFixed(5) : "42.05123"}
                aria-invalid={Boolean(geomError)}
                disabled={submitting}
                className={inputClass(Boolean(geomError), "tideline-mono")}
                value={latDraft}
                onChange={(e) => {
                  setLatDraft(e.target.value);
                  fieldErrors.clearField("observedGeom");
                  setSubmitError(null);
                }}
              />
            </div>

            <div>
              <label
                htmlFor="position-check-lng"
                className="block text-xs font-medium text-tideline-slate"
              >
                Observed longitude
              </label>
              <input
                id="position-check-lng"
                type="text"
                inputMode="decimal"
                placeholder={permittedCoords ? permittedCoords.lng.toFixed(5) : "-70.18456"}
                aria-invalid={Boolean(geomError)}
                disabled={submitting}
                className={inputClass(Boolean(geomError), "tideline-mono")}
                value={lngDraft}
                onChange={(e) => {
                  setLngDraft(e.target.value);
                  fieldErrors.clearField("observedGeom");
                  setSubmitError(null);
                }}
              />
            </div>
          </div>
          <FieldError msg={geomError} />
        </div>

        <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
          <div>
            <label
              htmlFor="position-check-accuracy"
              className="block text-xs font-medium text-tideline-slate"
            >
              GPS accuracy (m)
            </label>
            <input
              id="position-check-accuracy"
              type="text"
              inputMode="decimal"
              placeholder="Optional"
              aria-invalid={Boolean(fieldErrors.errors.accuracyM)}
              disabled={submitting}
              className={inputClass(Boolean(fieldErrors.errors.accuracyM), "tideline-mono")}
              value={accuracyDraft}
              onChange={(e) => {
                setAccuracyDraft(e.target.value);
                fieldErrors.clearField("accuracyM");
                setSubmitError(null);
              }}
            />
            <FieldError msg={fieldErrors.errors.accuracyM} />
          </div>

          <div>
            <label
              htmlFor="position-check-observed-at"
              className="block text-xs font-medium text-tideline-slate"
            >
              Observed at
            </label>
            <input
              id="position-check-observed-at"
              type="datetime-local"
              aria-invalid={Boolean(fieldErrors.errors.observedAt)}
              disabled={submitting}
              className={inputClass(Boolean(fieldErrors.errors.observedAt), "tideline-tabular")}
              value={observedAtDraft}
              onChange={(e) => {
                setObservedAtDraft(e.target.value);
                fieldErrors.clearField("observedAt");
                setSubmitError(null);
              }}
            />
            <FieldError msg={fieldErrors.errors.observedAt} />
          </div>

          <div>
            <label
              htmlFor="position-check-source"
              className="block text-xs font-medium text-tideline-slate"
            >
              Source
            </label>
            <select
              id="position-check-source"
              aria-invalid={Boolean(fieldErrors.errors.source)}
              disabled={submitting}
              className={inputClass(Boolean(fieldErrors.errors.source))}
              value={sourceDraft}
              onChange={(e) => {
                setSourceDraft(e.target.value as PositionCheckSource);
                fieldErrors.clearField("source");
                setSubmitError(null);
              }}
            >
              {POSITION_SOURCES.map((opt) => (
                <option key={opt.value} value={opt.value}>
                  {opt.label}
                </option>
              ))}
            </select>
            <FieldError msg={fieldErrors.errors.source} />
          </div>
        </div>

        <div>
          <label
            htmlFor="position-check-notes"
            className="block text-xs font-medium text-tideline-slate"
          >
            Notes (optional)
          </label>
          <StaffTextarea
            id="position-check-notes"
            rows={2}
            placeholder="Anchor chain, swing clearance, or survey notes"
            aria-invalid={Boolean(fieldErrors.errors.notes)}
            disabled={submitting}
            className={inputClass(Boolean(fieldErrors.errors.notes))}
            value={notesDraft}
            onValue={(next) => {
              setNotesDraft(next);
              fieldErrors.clearField("notes");
              setSubmitError(null);
            }}
          />
          <FieldError msg={fieldErrors.errors.notes} />
        </div>

        {submitError && (
          <div
            role="alert"
            className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-red-300 bg-red-50 px-3 py-2 text-xs text-red-800"
          >
            <span>{submitError}</span>
            <button
              type="button"
              onClick={() => void handleSubmit()}
              className="inline-flex min-h-9 items-center rounded-md border border-red-300 bg-white px-2.5 py-1 text-xs font-semibold text-red-800 hover:bg-red-100"
            >
              Retry
            </button>
          </div>
        )}

        <div className="flex flex-wrap items-center gap-2 pt-1">
          <button
            type={embedded ? "button" : "submit"}
            disabled={submitting}
            onClick={embedded ? () => void handleSubmit() : undefined}
            className="inline-flex min-h-11 w-full items-center justify-center rounded-lg border border-transparent bg-tideline-magenta px-4 py-2 text-xs font-semibold text-white transition-colors hover:bg-tideline-magenta-hover focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta disabled:opacity-50 sm:w-auto motion-reduce:transition-none"
          >
            {submitting ? "Recording…" : "Record position check"}
          </button>
          {onCancel && (
            <button
              type="button"
              disabled={submitting}
              onClick={onCancel}
              className="inline-flex min-h-11 w-full items-center justify-center rounded-lg border border-tideline-line bg-tideline-paper px-4 py-2 text-xs font-medium text-tideline-abyss transition-colors hover:bg-tideline-fog focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta disabled:opacity-50 sm:w-auto motion-reduce:transition-none"
            >
              Cancel
            </button>
          )}
        </div>
      </FormShell>
    </section>
  );
}
