import { useCallback, useEffect, useMemo, useRef, useState, type FormEvent } from "react";
import { Link } from "react-router";
import type { components } from "@harbor/core";
import { api } from "../auth/csrf";
import { useFlash } from "../flash/FlashProvider";
import { apiCall, serverField, serverMessage } from "../lib/apiCall";
import { useFormErrors, fieldBorder, FieldError } from "../lib/formErrors";
import { useAutosave } from "../lib/useAutosave";
import { Button } from "../ui/Button";
import { DynamicField, type FieldKind } from "../ui/DynamicField";
import type { DocumentConfig } from "../ui/DocumentField";
import { PolicyForm } from "./PolicyForm";
import { FormShell } from "../ui/FormShell";
import { SaveStatus } from "../ui/SaveStatus";

type Vessel = components["schemas"]["Vessel"];
type VesselType = components["schemas"]["VesselType"];
type VesselTypeField = components["schemas"]["VesselTypeField"];
type InsurancePolicy = components["schemas"]["InsurancePolicy"];

type VesselDraft = {
  vesselTypeId: string;
  name: string;
  length: string;
  commercial: boolean;
  insuranceId: string;
  fieldValues: Record<string, unknown>;
};

// A field/insurance "show" rule is visible when always-on, or commercial-only and the
// boater has flagged the vessel as commercial. (insurance_show also allows "never".)
export const effVisible = (show: string, commercial: boolean) =>
  show === "always" || (show === "commercial" && commercial);
// A requirement is effective when unconditionally required, or required-if-commercial and flagged.
export const effRequired = (req: string, commercial: boolean, commercialOnly = false) =>
  ((req === "required_to_submit" || req === "required") && (!commercialOnly || commercial)) ||
  (req === "required_if_commercial" && commercial);

function isDiscreteField(type: string): boolean {
  return type === "select" || type === "boolean" || type === "document";
}

function normalizeFieldValues(raw: Record<string, unknown> | undefined): Record<string, unknown> {
  const out: Record<string, unknown> = {};
  for (const [k, v] of Object.entries(raw ?? {})) {
    out[k] = typeof v === "boolean" || v == null || typeof v === "object" ? v : String(v);
  }
  return out;
}

function initialDraft(editing: Vessel | null, types: VesselType[]): VesselDraft {
  return {
    vesselTypeId: editing?.vesselTypeId ?? types[0]?.id ?? "",
    name: editing?.name ?? "",
    length: editing ? String(editing.lengthFt) : "",
    commercial: editing?.commercial ?? false,
    insuranceId: editing?.insurancePolicyId ?? "",
    fieldValues: normalizeFieldValues(editing?.fieldValues as Record<string, unknown> | undefined),
  };
}

// The smart vessel form: the chosen type + the commercial flag drive which fields render
// and which are required. Extracted from MyVessels so the Apply flow can reuse it to let
// an applicant add a boat inline instead of leaving the application to go create one
// (convention #15). When editing an existing vessel, changes autosave via useAutosave.
export function VesselForm({
  types,
  policies,
  editing,
  brand,
  onPolicyAdded,
  reloadPolicies,
  onSaved,
  onDone,
  onCancel,
  embedded,
  adminCustomerUserId,
  ownerUnknown = false,
  onBusyChange,
}: {
  types: VesselType[];
  policies: InsurancePolicy[];
  editing: Vessel | null;
  brand: string;
  onPolicyAdded: (p: InsurancePolicy) => void;
  reloadPolicies: () => Promise<void>;
  onSaved: (saved?: Vessel) => void;
  // True when rendered inside another <form> (e.g. the Apply page): nested forms are
  // invalid HTML and the inner submit never fires.
  embedded?: boolean;
  adminCustomerUserId?: string;
  ownerUnknown?: boolean;
  onBusyChange?: (busy: boolean) => void;
  onDone?: () => void;
  onCancel: () => void;
}) {
  const flash = useFlash();
  const fe = useFormErrors();
  const isEdit = editing != null;
  const close = onDone ?? onCancel;

  const seed = initialDraft(editing, types);
  const [vesselTypeId, setVesselTypeId] = useState(seed.vesselTypeId);
  const [name, setName] = useState(seed.name);
  const [length, setLength] = useState(seed.length);
  const [commercial, setCommercial] = useState(seed.commercial);
  const [insuranceId, setInsuranceId] = useState(seed.insuranceId);
  // Seed from the editing vessel, normalizing stored values to display form: the server
  // returns jsonb numbers as JS numbers, so coerce non-booleans to strings (matching the
  // create path + DynamicField's string inputs) — otherwise a saved number field would be
  // dropped on save and falsely flagged required. Booleans stay boolean (the checkbox).
  const [fieldValues, setFieldValues] = useState<Record<string, unknown>>(seed.fieldValues);
  const draftRef = useRef<VesselDraft>(seed);

  const [showPolicyForm, setShowPolicyForm] = useState(false);
  const [busy, setBusy] = useState(false);
  const [uploads, setUploads] = useState<Record<string, boolean>>({});

  const type = useMemo(() => types.find((t) => t.id === vesselTypeId), [types, vesselTypeId]);

  // Only the fields that are effectively visible for the current commercial flag.
  const visibleFields = useMemo<VesselTypeField[]>(
    () => (type?.fields ?? []).filter((f) => effVisible(f.show, commercial) && !(ownerUnknown && f.type === "document")),
    [type, commercial, ownerUnknown],
  );

  const visibleDocKeys = useMemo(
    () => new Set(visibleFields.filter((f) => f.type === "document").map((f) => f.key)),
    [visibleFields],
  );
  const uploading = Object.entries(uploads).some(([key, active]) => active && visibleDocKeys.has(key));
  const uploadingRef = useRef(uploading);
  uploadingRef.current = uploading;

  useEffect(() => {
    setUploads((current) => {
      const keys = Object.keys(current);
      if (keys.every((k) => visibleDocKeys.has(k))) return current;
      const next: Record<string, boolean> = {};
      for (const k of keys) {
        if (visibleDocKeys.has(k)) next[k] = current[k];
      }
      return next;
    });
  }, [visibleDocKeys]);

  const insuranceVisible = !ownerUnknown && !!type && effVisible(type.insuranceShow, commercial);
  const insuranceRequired = !!type && effRequired(type.insuranceRequired, commercial);

  const analyzeDraft = useCallback(
    (d: VesselDraft) => {
      const t = types.find((x) => x.id === d.vesselTypeId);
      const visFields = (t?.fields ?? []).filter(
        (f) => effVisible(f.show, d.commercial) && !(ownerUnknown && f.type === "document"),
      );
      const insVis = !ownerUnknown && !!t && effVisible(t.insuranceShow, d.commercial);
      const insReq = !!t && effRequired(t.insuranceRequired, d.commercial);

      const errs: Record<string, string> = {};
      const lenNum = Number(d.length);
      if (d.length.trim() === "" || !Number.isFinite(lenNum) || lenNum <= 0) {
        errs.length = "Length (ft) is required and must be greater than 0.";
      }

      for (const f of visFields) {
        if (effRequired(f.requirement, d.commercial, f.requiredCommercialOnly) && f.type !== "boolean") {
          const v = d.fieldValues[f.key];
          const filled = f.type === "document"
            ? (Array.isArray(v) ? v.length > 0 : typeof v === "string" && v !== "")
            : typeof v === "string" && v.trim() !== "";
          if (!filled) errs[`field.${f.key}`] = "This field is required.";
        }
      }
      if (insVis && insReq && d.insuranceId === "") {
        errs.insurance = "An insurance policy is required for this vessel.";
      }

      return { errs, lenNum, visFields, insVis };
    },
    [ownerUnknown, types],
  );

  const buildBody = useCallback(
    (d: VesselDraft, lenNum: number, visFields: VesselTypeField[], insVis: boolean): components["schemas"]["VesselInput"] => {
      const outValues: Record<string, unknown> = {};
      for (const f of visFields) {
        const v = d.fieldValues[f.key];
        if (f.type === "document") {
          if (v) outValues[f.key] = v;
        } else if (f.type === "boolean") {
          outValues[f.key] = !!v;
        } else if (typeof v === "string" && v !== "") {
          outValues[f.key] = f.type === "number" ? Number(v) : v;
        }
      }
      return {
        vesselTypeId: d.vesselTypeId,
        name: d.name.trim(),
        lengthFt: lenNum,
        commercial: d.commercial,
        insurancePolicyId: insVis && d.insuranceId !== "" ? d.insuranceId : null,
        fieldValues: outValues,
      };
    },
    [],
  );

  const validateEdit = useCallback((): boolean => {
    const { errs } = analyzeDraft(draftRef.current);
    if (Object.keys(errs).length > 0) {
      for (const [k, v] of Object.entries(errs)) fe.setFieldError(k, v);
      return false;
    }
    return true;
  }, [analyzeDraft, fe]);

  const saveEdit = useCallback(async () => {
    if (!editing) return { ok: true };
    fe.clearAll();
    const d = draftRef.current;
    const { lenNum, visFields, insVis } = analyzeDraft(d);
    const body = buildBody(d, lenNum, visFields, insVis);
    const res = await api.PUT("/vessels/{id}", { params: { path: { id: editing.id } }, body });
    if (!res.response.ok) {
      const field = serverField(res.error);
      const message = serverMessage(res.error);
      if (field && message) fe.setFieldError(field, message);
      return { ok: false, error: message ?? "Could not save vessel." };
    }
    onSaved(res.data);
    return { ok: true };
  }, [analyzeDraft, buildBody, editing, fe, onSaved]);

  const autosave = useAutosave({
    save: saveEdit,
    validate: validateEdit,
    enabled: isEdit,
  });

  useEffect(() => {
    onBusyChange?.(busy || uploading || autosave.status === "saving");
  }, [autosave.status, busy, uploading, onBusyChange]);

  // Reset form draft and autosave state only when switching to another vessel record.
  const editingId = editing?.id ?? null;
  const prevEditingIdRef = useRef(editingId);
  useEffect(() => {
    if (prevEditingIdRef.current === editingId) return;
    prevEditingIdRef.current = editingId;
    const next = initialDraft(editing, types);
    draftRef.current = next;
    setVesselTypeId(next.vesselTypeId);
    setName(next.name);
    setLength(next.length);
    setCommercial(next.commercial);
    setInsuranceId(next.insuranceId);
    setFieldValues(next.fieldValues);
    setUploads({});
    setShowPolicyForm(false);
    fe.clearAll();
    autosave.reset();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [editingId]);

  const setFieldValue = (key: string, fieldType: string, v: unknown) => {
    fe.clearField(`field.${key}`);
    const nextFields = { ...draftRef.current.fieldValues, [key]: v };
    draftRef.current = { ...draftRef.current, fieldValues: nextFields };
    setFieldValues(nextFields);
    if (isEdit) {
      if (isDiscreteField(fieldType)) void autosave.saveNow();
      else autosave.schedule();
    }
  };

  async function submit(e?: FormEvent) {
    e?.preventDefault();
    if (isEdit) {
      void autosave.flush();
      return;
    }
    if (busy || uploading) return;
    fe.clearAll();

    const d = draftRef.current;
    const { errs, lenNum, visFields, insVis } = analyzeDraft(d);
    if (Object.keys(errs).length > 0) {
      for (const [k, v] of Object.entries(errs)) fe.setFieldError(k, v);
      flash.error("Please fix the highlighted fields.");
      const order = ["length", ...visFields.map((f) => `field.${f.key}`), "insurance"];
      const firstKey = order.find((k) => k in errs);
      if (firstKey) {
        const el =
          firstKey === "length"
            ? document.getElementById("vessel-length")
            : firstKey === "insurance"
              ? document.getElementById("vessel-insurance")
              : document.getElementById(`vessel-field-${firstKey.slice(6)}`);
        el?.scrollIntoView({ block: "center" });
        el?.focus();
      }
      return;
    }

    setBusy(true);
    const body = buildBody(d, lenNum, visFields, insVis);

    try {
      await apiCall(
        () =>
          adminCustomerUserId || ownerUnknown
            ? api.POST("/admin/vessels", { body: { ...body, ...(ownerUnknown ? { ownerUnknown: true } : { customerUserId: adminCustomerUserId }) } })
            : api.POST("/vessels", { body }),
        {
          flash,
          success: "Vessel added.",
          onError: (_status, error) => {
            const field = serverField(error);
            const message = serverMessage(error);
            if (field && message) {
              fe.setFieldError(field, message);
              const id = field.startsWith("field.") ? `vessel-field-${field.slice(6)}`
                : field === "vesselTypeId" ? "vessel-type" : `vessel-${field}`;
              document.getElementById(id)?.focus();
            }
            return false;
          },
          onSuccess: (saved) => onSaved(saved),
        },
      );
    } catch {
      flash.error("The vessel could not be saved. Please try again.");
    } finally {
      setBusy(false);
    }
  }

  async function handleDone() {
    if (uploadingRef.current) return;
    const ok = await autosave.flush();
    if (ok) close();
  }

  return (
    <FormShell embedded={embedded} onSubmit={submit} className="space-y-4 rounded-xl border bg-white p-5 text-sm">
      <FieldError msg={fe.errors.customerUserId} />
      <label className="block">
        <span className="mb-1 block text-slate-600">Vessel type</span>
        <select
          id="vessel-type"
          aria-label="Vessel type"
          className="w-full rounded-lg border border-slate-300 px-3 py-2"
          value={vesselTypeId}
          onChange={(e) => {
            const val = e.target.value;
            draftRef.current = { ...draftRef.current, vesselTypeId: val };
            setVesselTypeId(val);
            fe.clearAll();
            if (isEdit) void autosave.saveNow();
          }}
        >
          {types.map((t) => (
            <option key={t.id} value={t.id}>
              {t.name}
            </option>
          ))}
        </select>
      </label>

      <label className="block">
        <span className="mb-1 block text-slate-600">Name</span>
        <input
          id="vessel-name"
          className="w-full rounded-lg border border-slate-300 px-3 py-2"
          value={name}
          onChange={(e) => {
            const val = e.target.value;
            draftRef.current = { ...draftRef.current, name: val };
            setName(val);
            if (isEdit) autosave.schedule();
          }}
          onBlur={isEdit ? () => void autosave.flush() : undefined}
          placeholder="e.g. Sea Otter"
        />
      </label>

      <label className="block">
        <span className="mb-1 block text-slate-600">
          Length (ft)<span className="text-red-500"> *</span>
        </span>
        <input
          id="vessel-length"
          type="number"
          step="any"
          className={`w-full rounded-lg border px-3 py-2 ${fieldBorder(fe.errors.length)}`}
          value={length}
          onChange={(e) => {
            const val = e.target.value;
            fe.clearField("length");
            draftRef.current = { ...draftRef.current, length: val };
            setLength(val);
            if (isEdit) autosave.schedule();
          }}
          onBlur={isEdit ? () => void autosave.flush() : undefined}
        />
        <FieldError msg={fe.errors.length} />
      </label>

      <label className="flex items-center gap-2">
        <input
          id="vessel-commercial"
          type="checkbox"
          checked={commercial}
          onChange={(e) => {
            const checked = e.target.checked;
            draftRef.current = { ...draftRef.current, commercial: checked };
            setCommercial(checked);
            if (isEdit) void autosave.saveNow();
          }}
        />
        <span className="text-slate-600">Used commercially?</span>
      </label>

      {visibleFields.map((f) => (
        <DynamicField
          key={f.key}
          field={{
            key: f.key,
            label: f.label,
            type: f.type as FieldKind,
            required: effRequired(f.requirement, commercial, f.requiredCommercialOnly),
            options: f.options,
            config: f.config as DocumentConfig | undefined,
          }}
          value={fieldValues[f.key]}
          onChange={(v) => setFieldValue(f.key, f.type, v)}
          onBlur={isEdit && !isDiscreteField(f.type) ? () => void autosave.flush() : undefined}
          error={fe.errors[`field.${f.key}`]}
          onDocumentBusyChange={(active) => setUploads((current) => ({ ...current, [f.key]: active }))}
          documentCustomerUserId={adminCustomerUserId}
          idPrefix="vessel-field"
        />
      ))}

      {insuranceVisible && (
        <div className="space-y-2">
          <label className="block">
            <span className="mb-1 block text-slate-600">
              Insurance policy{insuranceRequired && <span className="text-red-500"> *</span>}
            </span>
            <select
              id="vessel-insurance"
              aria-label="Insurance policy"
              className={`w-full rounded-lg border px-3 py-2 ${fieldBorder(fe.errors.insurance)}`}
              value={insuranceId}
              onChange={(e) => {
                const val = e.target.value;
                fe.clearField("insurance");
                draftRef.current = { ...draftRef.current, insuranceId: val };
                setInsuranceId(val);
                if (isEdit) void autosave.saveNow();
              }}
            >
              <option value="">— none —</option>
              {policies.map((p) => (
                <option key={p.id} value={p.id}>
                  {p.insuredName}
                </option>
              ))}
            </select>
            <FieldError msg={fe.errors.insurance} />
          </label>
          {adminCustomerUserId ? (
            <p className="text-xs text-slate-500">
              Only this customer's policies already shared with this municipality are available.
              {insuranceRequired && policies.length === 0 && " The customer must add and share the required policy before you save this vessel."}
            </p>
          ) : <><Link to="/account/insurance" className="text-xs underline mr-3" style={{ color: brand }}>
            Manage policies
          </Link>
          {showPolicyForm ? (
            <PolicyForm embedded
              brand={brand}
              onCancel={() => setShowPolicyForm(false)}
              onSaved={(p) => {
                onPolicyAdded(p);
                void reloadPolicies();
                draftRef.current = { ...draftRef.current, insuranceId: p.id };
                setInsuranceId(p.id);
                fe.clearField("insurance");
                setShowPolicyForm(false);
                if (isEdit) void autosave.saveNow();
              }}
            />
          ) : (
            <button
              type="button"
              className="text-sm underline"
              style={{ color: brand }}
              onClick={() => setShowPolicyForm(true)}
            >
              Add a policy
            </button>
          )}</>}
        </div>
      )}

      {isEdit ? (
        <div className="flex flex-wrap items-center gap-3 pt-2">
          <Button
            type="button"
            onClick={() => void handleDone()}
            disabled={uploading}
            style={{ background: brand }}
          >
            {uploading ? "Uploading…" : "Done"}
          </Button>
          <SaveStatus status={autosave.status} error={autosave.error} onRetry={() => void autosave.retry()} />
        </div>
      ) : (
        <div className="flex gap-2 pt-2">
          <Button
            type={embedded ? "button" : "submit"}
            onClick={embedded ? () => void submit() : undefined}
            disabled={busy || uploading}
            style={{ background: brand }}
          >
            {uploading ? "Uploading…" : busy ? "Saving…" : "Add vessel"}
          </Button>
          <Button type="button" variant="secondary" onClick={onCancel} disabled={busy || uploading}>
            Cancel
          </Button>
        </div>
      )}
    </FormShell>
  );
}
