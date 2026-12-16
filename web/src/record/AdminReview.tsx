import { useCallback, useEffect, useRef, useState } from "react";
import type { components } from "@harbor/core";
import { api } from "../auth/csrf";
import { useFlash } from "../flash/FlashProvider";
import { apiCall, serverField, serverMessage } from "../lib/apiCall";
import { requiredAtSubmit } from "../lib/fieldRequirement";
import { FieldError } from "../lib/formErrors";
import { geo, parsePoint, type Point } from "../lib/geojson";
import { HarborMap } from "../map/HarborMap";
import type { MapData } from "../map/useMapData";
import { DynamicField, type DynField, type FieldKind } from "../ui/DynamicField";
import { DetailsCard } from "../tideline/DetailsLayout";
import { StateGlyph } from "../tideline/StateGlyph";
import { useOptionalConsole } from "../nav/consoleState";
import { useRecordDraft, type AdminReviewDraft } from "../nav/recordDraftStore";

type Detail = components["schemas"]["AdminApplicationDetail"];
type ProposeRequest = components["schemas"]["ProposeRequest"];
type AssignRequest = components["schemas"]["AssignRequest"];

// A harbormaster-assigned field of the record's permit type (the harbormaster fills it at grant).
export type HMField = {
  id?: string;
  label: string;
  type: string;
  requirement?: string;
  options?: string[];
  config?: Record<string, unknown>;
};

// A mooring application has a non-empty kind (point / claim_existing); other permit types
// have an empty kind and need no map.
const isMooring = (d: Detail) => !!d.kind;

const PRIMARY_BTN_CLASS =
  "inline-flex min-h-11 items-center justify-center rounded-lg bg-tideline-magenta px-4 py-2 text-xs font-semibold text-white transition-colors hover:bg-tideline-magenta-hover focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta disabled:opacity-50 sm:min-h-10 motion-reduce:transition-none";

const SECONDARY_BTN_CLASS =
  "inline-flex min-h-11 items-center justify-center rounded-lg border border-tideline-line bg-tideline-paper px-3.5 py-2 text-xs font-medium text-tideline-abyss transition-colors hover:bg-tideline-fog focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta disabled:opacity-50 sm:min-h-10 motion-reduce:transition-none";

const DANGER_BTN_CLASS =
  "inline-flex min-h-11 items-center justify-center rounded-lg border border-[#EBC3DA] bg-tideline-paper px-3.5 py-2 text-xs font-medium text-tideline-magenta-hover transition-colors hover:bg-[#FBF0F6] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta disabled:opacity-50 sm:min-h-10 motion-reduce:transition-none";

const HM_FIELDS_WRAPPER_CLASS =
  "mt-3 space-y-3 border-t border-tideline-line pt-3 [&_label>span]:text-xs [&_label>span]:font-medium [&_label>span]:text-tideline-slate [&_input:not([type=checkbox]):not([type=file])]:min-h-11 [&_input:not([type=checkbox]):not([type=file])]:bg-tideline-paper [&_input:not([type=checkbox]):not([type=file])]:text-sm [&_input:not([type=checkbox]):not([type=file])]:text-tideline-abyss sm:[&_input:not([type=checkbox]):not([type=file])]:min-h-10 [&_textarea]:min-h-20 [&_textarea]:bg-tideline-paper [&_textarea]:text-sm [&_textarea]:text-tideline-abyss [&_select]:min-h-11 [&_select]:bg-tideline-paper [&_select]:text-sm [&_select]:text-tideline-abyss sm:[&_select]:min-h-10 [&_input]:focus-visible:outline-2 [&_input]:focus-visible:outline-offset-2 [&_input]:focus-visible:outline-tideline-magenta [&_textarea]:focus-visible:outline-2 [&_textarea]:focus-visible:outline-offset-2 [&_textarea]:focus-visible:outline-tideline-magenta [&_select]:focus-visible:outline-2 [&_select]:focus-visible:outline-offset-2 [&_select]:focus-visible:outline-tideline-magenta";

// AdminReview is the harbormaster's decision on a pending record: Approve (the one terminal
// action; for a mooring it places the mooring at the pin), Propose changes (moorings), Reject
// and Waitlist, plus the harbormaster-assigned fields and, for a mooring, the placement map with
// a draggable pin. Admin view only.
export function AdminReview({
  detail,
  mapData,
  hmFields,
  brand,
  onChanged,
  onEditProfile,
}: {
  detail: Detail;
  mapData: MapData | null;
  hmFields: HMField[];
  brand: string;
  onChanged: () => void;
  onEditProfile: () => void;
}) {
  const id = detail.id;
  const flash = useFlash();
  const consoleCtx = useOptionalConsole();
  const inConsole = Boolean(consoleCtx?.enabled);
  const {
    draft: reviewRecordDraft,
    setFieldDraft,
    setPlacementDraft,
    clearDraft,
  } = useRecordDraft(`application:${id}`);
  const savedReview = reviewRecordDraft?.adminReview;
  const savedReviewRef = useRef(savedReview);
  savedReviewRef.current = savedReview;

  const initialProposed =
    savedReview !== undefined ? savedReview.proposed : parsePoint(detail.point);
  const [proposed, setProposed] = useState<{ lng: number; lat: number } | null>(
    initialProposed,
  );
  const [validity, setValidity] = useState<{ valid: boolean; reasons: string[] } | null>(
    savedReview !== undefined ? savedReview.validity : null,
  );
  const [permit, setPermit] = useState(() => savedReview?.permit ?? "");
  const [hmValues, setHmValues] = useState<Record<string, unknown>>(
    () => savedReview?.hmValues ?? {},
  );
  const [specialConditions, setSpecialConditions] = useState(
    () => savedReview?.specialConditions ?? "",
  );
  const [specialConditionsError, setSpecialConditionsError] = useState<string | null>(null);
  const [grantPrompt, setGrantPrompt] = useState(false);
  const mooring = isMooring(detail);
  const profileComplete = detail.applicant.profileComplete;
  const load = onChanged;
  const validateSeqRef = useRef(0);
  const prevIdRef = useRef(id);

  function persistReviewDraft(patch: Partial<AdminReviewDraft>) {
    setFieldDraft({
      adminReview: {
        permit,
        specialConditions,
        hmValues,
        proposed,
        validity,
        ...patch,
      },
    });
  }

  const validate = useCallback(
    async (lng: number, lat: number) => {
      const seq = ++validateSeqRef.current;
      const point: Point = { type: "Point", coordinates: [lng, lat] };
      const { data } = await api.POST("/moorings/validate", { body: { point: geo(point) } });
      if (seq !== validateSeqRef.current) return;
      if (data) {
        const nextValidity = data as { valid: boolean; reasons: string[] };
        setValidity(nextValidity);
        if (savedReviewRef.current) {
          setFieldDraft({
            adminReview: {
              ...savedReviewRef.current,
              validity: nextValidity,
            },
          });
        }
      }
    },
    [setFieldDraft],
  );

  const requestedRef = useRef(proposed);
  useEffect(() => {
    if (prevIdRef.current !== id) {
      prevIdRef.current = id;
      ++validateSeqRef.current;
      const nextSaved = savedReviewRef.current;
      const nextProposed =
        nextSaved !== undefined ? nextSaved.proposed : parsePoint(detail.point);
      const nextValidity = nextSaved !== undefined ? nextSaved.validity : null;
      setProposed(nextProposed);
      setValidity(nextValidity);
      setPermit(nextSaved?.permit ?? "");
      setHmValues(nextSaved?.hmValues ?? {});
      setSpecialConditions(nextSaved?.specialConditions ?? "");
      setSpecialConditionsError(null);
      setGrantPrompt(false);
      requestedRef.current = nextProposed;
      if (mooring && nextProposed && !nextValidity) {
        void validate(nextProposed.lng, nextProposed.lat);
      }
    }
  }, [detail.point, id, mooring, validate]);

  useEffect(() => {
    const r = requestedRef.current;
    if (mooring && r && !validity) void validate(r.lng, r.lat);
    // Validate the initial requested point once when none has run yet.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [mooring, validate]);

  const savedProposed = savedReview?.proposed;
  const savedValidity = savedReview?.validity;
  useEffect(() => {
    if (!savedProposed) return;
    setProposed((prev) =>
      prev && prev.lng === savedProposed.lng && prev.lat === savedProposed.lat
        ? prev
        : savedProposed,
    );
    if (savedValidity) {
      setValidity(savedValidity);
    }
  }, [savedProposed, savedValidity]);

  const loaFt = detail.vessel?.lengthFt ?? detail.vesselSnapshot?.loaFt ?? null;
  const radiusM = loaFt != null ? loaFt * 0.3048 + (mapData?.settings.mooringSwingAllowanceM ?? 5) : null;
  const movePin = (lng: number, lat: number) => {
    const nextPoint = { lng, lat };
    setProposed(nextPoint);
    persistReviewDraft({ proposed: nextPoint, validity: null });
    void validate(lng, lat);
  };

  type SimpleVerb = "reject" | "waitlist";
  function simpleCall(verb: SimpleVerb) {
    switch (verb) {
      case "reject":
        return api.POST("/admin/applications/{id}/reject", { params: { path: { id } }, body: {} });
      case "waitlist":
        return api.POST("/admin/applications/{id}/waitlist", { params: { path: { id } }, body: {} });
    }
  }

  async function simpleAction(verb: SimpleVerb, successMsg: string) {
    await apiCall(() => simpleCall(verb), {
      flash,
      success: successMsg,
      errors: { 409: "That action isn't allowed from the current status." },
      onSuccess: () => {
        clearDraft();
        void load();
      },
    });
  }

  async function propose() {
    if (!proposed) {
      flash.error("Drag the pin to the spot you want to propose.");
      return;
    }
    const point: Point = { type: "Point", coordinates: [proposed.lng, proposed.lat] };
    const body: ProposeRequest = { point: geo(point), permitNumber: permit || undefined };
    await apiCall(() => api.POST("/admin/applications/{id}/propose", { params: { path: { id } }, body }), {
      flash,
      success: "Proposal sent to the applicant.",
      errors: {
        422: "That location isn't allowed — move the pin to valid water.",
        409: "Can't propose from the current status.",
      },
      onSuccess: () => {
        clearDraft();
        void load();
      },
    });
  }

  async function grant(conditional = false) {
    if (!permit.trim()) {
      flash.error("Assign a permit number before granting.");
      return;
    }
    const trimmedSpecial = specialConditions.trim();
    if ([...trimmedSpecial].length > 5000) {
      const msg = "Special conditions must be 5000 characters or fewer.";
      setSpecialConditionsError(msg);
      flash.error(msg);
      return;
    }
    setSpecialConditionsError(null);
    const point: Point | null =
      mooring && proposed ? { type: "Point", coordinates: [proposed.lng, proposed.lat] } : null;
    const body: AssignRequest = { permitNumber: permit.trim(), point: point ? geo(point) : undefined };
    if (conditional) body.conditional = true;
    if (hmFields.length > 0) body.fieldValues = hmValues;
    if (trimmedSpecial) body.specialConditions = trimmedSpecial;

    const { response, error } = await api.POST("/admin/applications/{id}/grant", { params: { path: { id } }, body });
    if (response.status === 200 || response.status === 204) {
      clearDraft();
      flash.success(
        conditional ? "Granted conditionally — the applicant must complete their profile." : "Permit granted.",
      );
      void load();
      return;
    }
    if (response.status === 422) {
      flash.error("That location isn't allowed — move the pin to valid water.");
      return;
    }
    if (response.status === 400) {
      const msg = serverMessage(error) ?? "Fill in the required harbormaster-assigned fields.";
      if (serverField(error) === "specialConditions") {
        setSpecialConditionsError(msg);
      }
      flash.error(msg);
      return;
    }
    if (response.status === 409) {
      if (!conditional && profileComplete === false) {
        setGrantPrompt(true);
        return;
      }
      flash.error("Approve the application first, or the spot is already taken.");
      return;
    }
    flash.error("Could not grant the permit.");
  }

  const status = detail.status;
  const isPending = ["submitted", "under_review", "approved", "awaiting_applicant"].includes(status);
  const requestedText = proposed ? `${proposed.lat.toFixed(5)}, ${proposed.lng.toFixed(5)}` : null;
  const isPlacingOnChart = Boolean(
    reviewRecordDraft?.placement?.active &&
      reviewRecordDraft.placement.kind === "application",
  );
  const startChartPlacement = () => {
    if (isPlacingOnChart) {
      setPlacementDraft(null);
      return;
    }
    const effectiveRadiusM = radiusM ?? mapData?.settings.defaultReservedRadiusM ?? 15;
    setPlacementDraft({
      active: true,
      kind: "application",
      recordId: id,
      label: "Place application mooring",
      point: proposed,
      radiusM: effectiveRadiusM,
      vesselLoaFt: loaFt,
      valid: proposed ? (validity?.valid ?? null) : null,
      validating: false,
      reasons: proposed ? (validity?.reasons ?? []) : [],
      message: null,
      submitError: null,
      submitting: false,
    });
  };

  return (
    <div id="admin-review-section" className="space-y-6">
      <DetailsCard
        title={status === "granted" ? "Review & placement" : "Review & decision"}
        headingId="admin-review-heading"
        action={
          <span className="text-xs text-tideline-muted">
            {mooring ? "Mooring application" : "Application"}
          </span>
        }
        className={isPending ? "border-tideline-line border-l-[3px] border-l-tideline-magenta space-y-4" : "space-y-4"}
      >
        {isPending ? (
          <div className="space-y-3">
            <div className="flex flex-wrap items-end gap-2.5">
              <label className="min-w-[190px] flex-1 block">
                <span className="mb-1 block text-xs font-medium text-tideline-slate">
                  {mooring ? "Permit number (required — the mooring's name)" : "Permit number (required)"}
                </span>
                <input
                  type="text"
                  value={permit}
                  onChange={(e) => {
                    const nextPermit = e.target.value;
                    setPermit(nextPermit);
                    persistReviewDraft({ permit: nextPermit });
                  }}
                  placeholder={mooring ? "e.g. M-2026-014" : "e.g. KR-2026-014"}
                  className="min-h-11 w-full rounded-lg border border-tideline-line bg-tideline-paper px-3 py-2 tideline-mono text-sm text-tideline-abyss placeholder:text-tideline-muted focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta sm:min-h-10"
                />
              </label>
              <button type="button" onClick={() => void grant()} className={PRIMARY_BTN_CLASS}>
                {mooring ? "Approve & place mooring" : "Approve & issue permit"}
              </button>
              {profileComplete === false && (
                <button type="button" onClick={() => void grant(true)} className={SECONDARY_BTN_CLASS}>
                  Grant conditionally
                </button>
              )}
            </div>

            <div className="flex flex-wrap gap-2">
              {mooring && (
                <button type="button" onClick={() => void propose()} className={SECONDARY_BTN_CLASS}>
                  Propose changes
                </button>
              )}
              {(status === "submitted" || status === "under_review") && (
                <button
                  type="button"
                  onClick={() => void simpleAction("waitlist", "Moved to the waitlist.")}
                  className={SECONDARY_BTN_CLASS}
                >
                  Waitlist
                </button>
              )}
              <button
                type="button"
                onClick={() => void simpleAction("reject", "Rejected.")}
                className={DANGER_BTN_CLASS}
              >
                Reject
              </button>
            </div>
          </div>
        ) : status === "granted" ? (
          <p className="text-sm text-tideline-slate">
            Permit issued. Its number, payments and revoke are below.
          </p>
        ) : status === "proposed" ? (
          <p className="text-sm text-tideline-slate">
            Proposed — awaiting the applicant's response.
          </p>
        ) : (
          <p className="text-sm text-tideline-slate">
            Status: <span className="font-medium text-tideline-abyss">{status.replace(/_/g, " ")}</span>.
          </p>
        )}

        {isPending && hmFields.length > 0 && (
          <div className={HM_FIELDS_WRAPPER_CLASS}>
            <p className="text-xs font-semibold uppercase tracking-wide text-tideline-muted">
              Harbormaster-assigned fields
            </p>
            <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
              {hmFields.map((f) => (
                <DynamicField
                  key={f.id}
                  field={{
                    key: f.id!,
                    label: f.label,
                    type: f.type as FieldKind,
                    required: requiredAtSubmit(f.requirement),
                    options: f.options ?? undefined,
                    config: f.config as DynField["config"],
                  }}
                  value={hmValues[f.id!]}
                  onChange={(v) => {
                    const nextHm = { ...hmValues, [f.id!]: v };
                    setHmValues(nextHm);
                    persistReviewDraft({ hmValues: nextHm });
                  }}
                  idPrefix="hm-field"
                />
              ))}
            </div>
          </div>
        )}

        {isPending && (
          <div className="border-t border-tideline-line pt-3">
            <label className="block">
              <span className="mb-1 block text-xs font-medium text-tideline-slate">
                Special conditions (optional)
              </span>
              <textarea
                id="grant-specialConditions"
                rows={3}
                className={`w-full rounded-lg border bg-tideline-paper px-3 py-2 text-sm text-tideline-abyss placeholder:text-tideline-muted focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta ${
                  specialConditionsError ? "border-tideline-magenta" : "border-tideline-line"
                }`}
                value={specialConditions}
                onChange={(e) => {
                  const nextSpecial = e.target.value;
                  setSpecialConditions(nextSpecial);
                  persistReviewDraft({ specialConditions: nextSpecial });
                  if (specialConditionsError) setSpecialConditionsError(null);
                }}
                placeholder="Add conditions specific to this permit"
              />
              <FieldError msg={specialConditionsError ?? undefined} />
              <span className="mt-1 block text-xs text-tideline-muted">
                Saved on this permit and included in the grant email.
              </span>
            </label>
          </div>
        )}

        {grantPrompt && (
          <div className="rounded-xl border border-[#EBC3DA] bg-[#FBF0F6] p-3.5 text-sm text-tideline-magenta-hover">
            <p className="font-semibold">The applicant's profile is incomplete.</p>
            <p className="mt-0.5 text-xs">
              Grant conditionally (they must finish their profile to finalize the permit), or fill in
              their info below first.
            </p>
            <div className="mt-2.5 flex flex-wrap gap-2">
              <button
                type="button"
                onClick={() => {
                  setGrantPrompt(false);
                  void grant(true);
                }}
                className={PRIMARY_BTN_CLASS}
              >
                Grant conditionally
              </button>
              <button
                type="button"
                onClick={() => {
                  setGrantPrompt(false);
                  onEditProfile();
                }}
                className={SECONDARY_BTN_CLASS}
              >
                Fill in their info
              </button>
            </div>
          </div>
        )}
      </DetailsCard>

      {mooring && (
        <DetailsCard
          title="Placement"
          headingId="placement-heading"
          action={
            validity ? (
              <StateGlyph
                state={validity.valid ? "held" : "lapses_soon"}
                label={validity.valid ? "✓ valid location" : `✗ ${validity.reasons.join(", ") || "invalid"}`}
                size="sm"
              />
            ) : undefined
          }
          className="space-y-3"
        >
          <p className="text-xs text-tideline-slate">
            {detail.point
              ? inConsole
                ? "Place or adjust the mooring location on the live harbor chart. Placement is re-checked on grant."
                : "Drag the pin to move the mooring before granting. Placement is re-checked on grant."
              : "This is a claim of an existing mooring; granting keeps its location."}
          </p>
          {!inConsole && (
            <div className="overflow-hidden rounded-xl border border-tideline-line">
              <HarborMap
                size="panel"
                height={420}
                data={mapData}
                brand={brand}
                admin
                focus={requestedRef.current}
                pin={proposed ? { lng: proposed.lng, lat: proposed.lat, radiusM, valid: validity?.valid ?? null } : null}
                onPinMove={movePin}
              />
            </div>
          )}
          {inConsole && isPending && (
            <div>
              <button
                type="button"
                aria-pressed={isPlacingOnChart}
                onClick={startChartPlacement}
                className={isPlacingOnChart ? PRIMARY_BTN_CLASS : SECONDARY_BTN_CLASS}
              >
                Place on chart
              </button>
            </div>
          )}
          {requestedText && (
            <p className="text-xs text-tideline-muted">
              Pin: <span className="tideline-mono text-tideline-abyss">{requestedText}</span>
            </p>
          )}
        </DetailsCard>
      )}
    </div>
  );
}
