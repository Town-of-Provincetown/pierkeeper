import { useMemo } from "react";
import { api } from "../auth/csrf";
import { useFlash } from "../flash/FlashProvider";
import { serverMessage } from "../lib/apiCall";
import { geo, type Point } from "../lib/geojson";
import { formatPlacementHazards } from "../map/placementValidation";
import { refetchMapData } from "../map/useMapData";
import { useConsole } from "./consoleState";
import { useRecordDraft, type PlacementDraft } from "./recordDraftStore";

export function draftKeyForSelectedRecord(
  selectedRecord: { kind: string; id: string; route: string } | null,
): string | null {
  if (!selectedRecord) return null;
  if (selectedRecord.kind === "mooring") return `mooring:${selectedRecord.id}`;
  if (
    selectedRecord.kind === "application" ||
    selectedRecord.route.startsWith("/console/applications/")
  ) {
    return `application:${selectedRecord.id}`;
  }
  return null;
}

/**
 * Floating live-chart bar rendered above the chart during mooring move or application placement.
 */
export function ChartPlacementBar() {
  const { position, selectedRecord } = useConsole();
  const flash = useFlash();
  const recordKey = useMemo(() => draftKeyForSelectedRecord(selectedRecord), [selectedRecord]);
  const { draft, setPlacementDraft, setFieldDraft, recordCommitted } = useRecordDraft(recordKey);

  const placement: PlacementDraft | null =
    draft?.placement && draft.placement.active ? draft.placement : null;

  if (!placement || position === "full") {
    return null;
  }

  const coordsText = placement.point
    ? `${placement.point.lat.toFixed(5)}, ${placement.point.lng.toFixed(5)}`
    : null;

  const canConfirm = Boolean(
    placement.point && !placement.validating && placement.valid === true && !placement.submitting,
  );

  const statusText = !placement.point
    ? "Click water on the chart to set position"
    : placement.validating
      ? "Checking location…"
      : placement.valid === true
        ? "Valid location"
        : formatPlacementHazards(placement.reasons, placement.message);

  const statusToneClass = !placement.point
    ? "text-tideline-slate"
    : placement.validating
      ? "text-tideline-slate"
      : placement.valid === true
        ? "text-emerald-800"
        : "text-tideline-magenta-hover font-medium";

  const handleConfirm = async () => {
    const pt = placement.point;
    if (!pt || placement.validating || placement.valid !== true || placement.submitting) return;
    const point: Point = { type: "Point", coordinates: [pt.lng, pt.lat] };

    if (placement.kind === "application") {
      setFieldDraft({
        adminReview: {
          permit: draft?.adminReview?.permit ?? "",
          specialConditions: draft?.adminReview?.specialConditions ?? "",
          hmValues: draft?.adminReview?.hmValues ?? {},
          proposed: pt,
          validity: { valid: true, reasons: [] },
        },
      });
      setPlacementDraft(null);
      flash.success("Placement point updated.");
      return;
    }

    setPlacementDraft((cur) =>
      cur ? { ...cur, submitting: true, submitError: null } : cur ?? null,
    );

    try {
      const { error, response } = await api.PUT("/admin/moorings/{id}", {
        params: { path: { id: placement.recordId } },
        body: { geom: geo(point) },
      });
      if (!response.ok) {
        const msg =
          serverMessage(error) ?? "That location isn't allowed — move the pin to valid water.";
        setPlacementDraft((cur) =>
          cur ? { ...cur, submitting: false, submitError: msg } : cur ?? null,
        );
        flash.error(msg);
        return;
      }

      recordCommitted({ geom: point });
      void refetchMapData();
      flash.success("Mooring position updated.");
    } catch {
      const msg = "Could not save mooring position.";
      setPlacementDraft((cur) =>
        cur ? { ...cur, submitting: false, submitError: msg } : cur ?? null,
      );
      flash.error(msg);
    }
  };

  const handleCancel = () => {
    if (placement.submitting) return;
    setPlacementDraft(null);
  };

  const positionClass =
    position === "left"
      ? "bottom-4 right-3 md:right-16"
      : position === "right"
        ? "bottom-4 left-3"
        : "bottom-4 left-1/2 -translate-x-1/2";

  return (
    <section
      aria-label={`Chart placement for ${placement.label}`}
      data-chart-placement-bar="true"
      className={`tideline-glass-place tideline-type fixed ${positionClass} z-[26] flex w-max max-w-[calc(100vw-1.5rem)] flex-wrap items-center gap-3 rounded-2xl border border-tideline-line px-3.5 py-2.5 shadow-lg print:hidden`}
    >
      <div className="min-w-0 space-y-0.5">
        <div className="flex flex-wrap items-center gap-2 text-xs">
          <span className="font-semibold text-tideline-abyss">{placement.label}</span>
          {coordsText && (
            <span className="tideline-mono text-tideline-slate">{coordsText}</span>
          )}
        </div>
        <p className={`text-xs ${statusToneClass}`}>{statusText}</p>
        {placement.submitError && (
          <p role="alert" className="text-xs font-medium text-tideline-magenta-hover">
            {placement.submitError}
          </p>
        )}
      </div>

      <div className="flex items-center gap-2">
        <button
          type="button"
          onClick={() => void handleConfirm()}
          disabled={!canConfirm}
          className="inline-flex min-h-11 items-center justify-center rounded-lg bg-tideline-magenta px-3.5 py-2 text-xs font-semibold text-white transition-colors hover:bg-tideline-magenta-hover focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta disabled:cursor-not-allowed disabled:opacity-50 motion-reduce:transition-none"
        >
          {placement.submitting ? "Saving…" : "Confirm"}
        </button>
        <button
          type="button"
          onClick={handleCancel}
          disabled={placement.submitting}
          className="inline-flex min-h-11 items-center justify-center rounded-lg border border-tideline-line bg-tideline-paper px-3 py-2 text-xs font-medium text-tideline-abyss transition-colors hover:bg-tideline-fog focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta disabled:opacity-50 motion-reduce:transition-none"
        >
          Cancel
        </button>
      </div>
    </section>
  );
}
