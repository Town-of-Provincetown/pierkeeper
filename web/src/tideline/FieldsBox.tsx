import {
  useCallback,
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { apiPath } from "../lib/appBase";
import { useFormErrors } from "../lib/formErrors";
import { formatDay } from "../lib/format";
import { formatPhone } from "../lib/phone";
import { useAutosave, type AutosaveResult } from "../lib/useAutosave";
import { formatAddress } from "../people/display";
import {
  DynamicField,
  type AddressValue,
  type DynField,
  type FieldKind,
} from "../ui/DynamicField";
import type { DocumentConfig } from "../ui/DocumentField";
import { FormShell } from "../ui/FormShell";
import { SaveStatus } from "../ui/SaveStatus";
import { useOptionalRecordDraftStore, useRecordDraft } from "../nav/recordDraftStore";
import { useContextSlug } from "../tenant/context";
import { DetailsCard } from "./DetailsLayout";
import { MentionText } from "../ui/MentionText";

export type FieldsBoxFieldKind = FieldKind;

export interface FieldsBoxField {
  /** Unique field key for value lookup, element ids, and server errors. */
  key: string;
  /** Display label from the server field definition. */
  label: string;
  /** Field input and display type. */
  type: FieldsBoxFieldKind;
  /** Optional unit label shown after numeric values (for example "ft"). */
  unit?: string;
  /** Require a non-empty value when editing. */
  required?: boolean;
  /** Allowed values when type is "select". */
  options?: string[];
  /** Upload rules when type is "document". */
  config?: DocumentConfig;
  /** Render the field label in Geist Mono (.tideline-mono), e.g. for unconfigured keys. */
  labelMono?: boolean;
  /** Render the read-only value in Geist Mono (.tideline-mono). */
  mono?: boolean;
  /** Render the read-only value in tabular numerals (.tideline-tabular). */
  tabular?: boolean;
  /** Span both columns in the desktop grid. */
  fullWidth?: boolean;
  /** Only staff read this text, so "@" can link a person or a vessel in it (type "textarea"). */
  staffText?: boolean;
  /** Allow inline editing for this field when canEdit is true. Defaults to true. */
  editable?: boolean;
  /** Optional custom read-only formatter for non-empty values. */
  formatValue?: (value: unknown) => ReactNode;
  /** Optional display labels keyed by document id. */
  documentNames?: Record<string, string>;
}

export type FieldsBoxSaveResult =
  | AutosaveResult
  | { ok: boolean; error?: string; fieldErrors?: Record<string, string> };

export interface FieldsBoxProps {
  /** Card heading text. */
  title: string;
  /** Optional explicit heading id for aria-labelledby. */
  headingId?: string;
  /** Ordered field definitions from the server. */
  fields: readonly FieldsBoxField[];
  /** Current record field values keyed by field key. */
  values: Record<string, unknown>;
  /** Card loading or failure state. */
  status?: "ready" | "loading" | "empty" | "error";
  loadingMessage?: string;
  emptyMessage?: string;
  errorMessage?: string;
  retryLabel?: string;
  onRetry?: () => void;
  /** Enable inline Edit and Unknown · Add controls for authorized viewers. */
  canEdit?: boolean;
  /** Force read-only view even if canEdit is set. */
  readOnly?: boolean;
  /** Optional plain explanation shown to read-only viewers. */
  readOnlyNote?: string;
  /** Autosave callback receiving serialized field values. */
  onSave?: (values: Record<string, unknown>) => Promise<FieldsBoxSaveResult> | FieldsBoxSaveResult;
  /** Optional validation callback returning field error messages keyed by field key. */
  validate?: (values: Record<string, unknown>) => Record<string, string>;
  /** Set true when rendered inside another form so FormShell renders a <div>. */
  embedded?: boolean;
  /** Prefix for input element ids (`${idPrefix}-${field.key}`). */
  idPrefix?: string;
  /** Record identifier used to reset draft state when switching records. */
  recordKey?: string | number;
  /** Optional record-draft store key to persist unsaved form drafts across unmounts. */
  draftKey?: string;
  /** Customer user id forwarded to DocumentField for admin uploads. */
  documentCustomerUserId?: string;
  /** Link builder for document download URLs. Defaults to apiPath(`/documents/${id}`). */
  documentHref?: (docId: string, field: FieldsBoxField) => string;
  /** Debounce delay in milliseconds for autosave. Defaults to 800. */
  autosaveDelayMs?: number;
  /** Label for the card header edit button. Defaults to "Edit". */
  editLabel?: string;
  /** Optional override when clicking the header edit button (e.g. opening a full record form). */
  onEdit?: () => void;
  /** Label for the button that exits edit mode. Defaults to "Done". */
  doneLabel?: string;
  className?: string;
}

type DocumentItem = {
  id: string;
  name?: string;
  href?: string;
};

const DEFAULT_MONO_KEYS = new Set([
  "hull_id",
  "registration_number",
  "documentation_number",
  "serial_number",
  "uscg_number",
  "permit_number",
  "llnr",
]);

const ACTION_BUTTON_CLASS =
  "inline-flex min-h-11 items-center justify-center rounded-lg border border-tideline-line bg-tideline-paper px-3 py-1.5 text-xs font-medium text-tideline-abyss transition-colors hover:bg-tideline-fog focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta disabled:opacity-50 sm:min-h-8 motion-reduce:transition-none";

const ADD_BUTTON_CLASS =
  "inline-flex min-h-11 items-center rounded-md px-2 font-medium text-tideline-abyss underline decoration-tideline-line underline-offset-3 transition-colors hover:text-tideline-magenta-hover hover:decoration-tideline-magenta-hover focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta sm:min-h-7 sm:px-1 motion-reduce:transition-none";

const DOCUMENT_LINK_CLASS =
  "inline-flex min-h-11 items-center font-medium text-tideline-abyss underline decoration-tideline-line underline-offset-3 transition-colors hover:text-tideline-magenta-hover hover:decoration-tideline-magenta-hover focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta rounded-xs break-all sm:min-h-0 motion-reduce:transition-none";

const EDIT_WRAPPER_CLASS =
  "space-y-4 [&_label>span]:text-xs [&_label>span]:font-medium [&_label>span]:text-tideline-slate [&_input:not([type=checkbox]):not([type=file])]:min-h-11 [&_input:not([type=checkbox]):not([type=file])]:bg-tideline-paper [&_input:not([type=checkbox]):not([type=file])]:text-sm [&_input:not([type=checkbox]):not([type=file])]:text-tideline-abyss sm:[&_input:not([type=checkbox]):not([type=file])]:min-h-10 [&_textarea]:min-h-20 [&_textarea]:bg-tideline-paper [&_textarea]:text-sm [&_textarea]:text-tideline-abyss [&_select]:min-h-11 [&_select]:bg-tideline-paper [&_select]:text-sm [&_select]:text-tideline-abyss sm:[&_select]:min-h-10 [&_input[type=file]]:min-h-11 [&_input[type=file]]:py-2 sm:[&_input[type=file]]:min-h-10 [&_input[type=checkbox]]:h-5 [&_input[type=checkbox]]:w-5 [&_input]:focus-visible:outline-2 [&_input]:focus-visible:outline-offset-2 [&_input]:focus-visible:outline-tideline-magenta [&_textarea]:focus-visible:outline-2 [&_textarea]:focus-visible:outline-offset-2 [&_textarea]:focus-visible:outline-tideline-magenta [&_select]:focus-visible:outline-2 [&_select]:focus-visible:outline-offset-2 [&_select]:focus-visible:outline-tideline-magenta";

function isDiscreteField(type: FieldsBoxFieldKind): boolean {
  return type === "select" || type === "boolean" || type === "document";
}

function hasAddressContent(value: unknown): boolean {
  if (typeof value === "string") return value.trim() !== "";
  if (!value || typeof value !== "object") return false;
  const addr = value as AddressValue;
  return [addr.street, addr.street2, addr.city, addr.state, addr.zip].some(
    (part) => typeof part === "string" && part.trim() !== "",
  );
}

function hasCompleteRequiredAddress(value: unknown): boolean {
  if (typeof value === "string") return value.trim() !== "";
  if (!value || typeof value !== "object") return false;
  const addr = value as AddressValue;
  return Boolean(
    addr.street?.trim() && addr.city?.trim() && addr.state?.trim() && addr.zip?.trim(),
  );
}

function extractDocumentItems(value: unknown): DocumentItem[] {
  const list = Array.isArray(value) ? value : [value];
  const items: DocumentItem[] = [];
  for (const entry of list) {
    if (typeof entry === "string") {
      const id = entry.trim();
      if (id) items.push({ id });
      continue;
    }
    if (entry && typeof entry === "object") {
      const obj = entry as { id?: unknown; name?: unknown; href?: unknown; url?: unknown };
      const id = typeof obj.id === "string" ? obj.id.trim() : "";
      const name = typeof obj.name === "string" && obj.name.trim() ? obj.name.trim() : undefined;
      const href =
        typeof obj.href === "string" && obj.href.trim()
          ? obj.href.trim()
          : typeof obj.url === "string" && obj.url.trim()
            ? obj.url.trim()
            : undefined;
      if (id || href) {
        items.push({ id: id || href || "", name, href });
      }
    }
  }
  return items;
}

/**
 * Determine whether a field value counts as missing ("Unknown").
 * Boolean false and numeric 0 are valid recorded values, not missing.
 */
export function isFieldValueEmpty(type: FieldsBoxFieldKind, value: unknown): boolean {
  if (type === "boolean") {
    return typeof value !== "boolean";
  }
  if (type === "number") {
    if (typeof value === "number") return !Number.isFinite(value);
    if (typeof value === "string") {
      const trimmed = value.trim();
      return trimmed === "" || !Number.isFinite(Number(trimmed));
    }
    return true;
  }
  if (type === "address") {
    return !hasAddressContent(value);
  }
  if (type === "document") {
    return extractDocumentItems(value).length === 0;
  }
  if (typeof value === "number") {
    return !Number.isFinite(value);
  }
  return typeof value !== "string" || value.trim() === "";
}

/**
 * Format a recorded non-document field value for read-only display.
 */
export function formatFieldValue(field: FieldsBoxField, value: unknown): string {
  if (isFieldValueEmpty(field.type, value)) return "Unknown";
  if (field.type === "boolean") {
    return value === true ? "Yes" : "No";
  }
  if (field.type === "number") {
    const numText = typeof value === "number" ? String(value) : String(value).trim();
    return field.unit ? `${numText} ${field.unit}` : numText;
  }
  if (field.type === "date") {
    return formatDay(String(value).trim());
  }
  if (field.type === "address") {
    return typeof value === "string" ? value.trim() : formatAddress(value);
  }
  if (field.key === "phone" && typeof value === "string") {
    return formatPhone(value) || value.trim();
  }
  return String(value);
}

function coerceFieldValues(
  fields: readonly FieldsBoxField[],
  raw: Record<string, unknown>,
): Record<string, unknown> {
  const out: Record<string, unknown> = {};
  for (const field of fields) {
    const value = raw[field.key];
    if (value == null) continue;
    if (field.type === "boolean") {
      if (typeof value === "boolean") out[field.key] = value;
      continue;
    }
    if (field.type === "address") {
      out[field.key] = typeof value === "object" ? { ...(value as AddressValue) } : value;
      continue;
    }
    if (field.type === "document") {
      if (Array.isArray(value)) {
        out[field.key] = value
          .map((item) =>
            typeof item === "string"
              ? item.trim()
              : item && typeof item === "object" && typeof (item as { id?: unknown }).id === "string"
                ? (item as { id: string }).id.trim()
                : "",
          )
          .filter(Boolean);
      } else if (typeof value === "string" && value.trim()) {
        out[field.key] = value.trim();
      } else if (value && typeof value === "object" && typeof (value as { id?: unknown }).id === "string") {
        const id = (value as { id: string }).id.trim();
        if (id) out[field.key] = id;
      }
      continue;
    }
    if (field.key === "phone" && typeof value === "string") {
      out[field.key] = formatPhone(value);
      continue;
    }
    out[field.key] = String(value);
  }
  return out;
}

function serializeFieldValues(
  fields: readonly FieldsBoxField[],
  draft: Record<string, unknown>,
  rawValues: Record<string, unknown>,
  touchedBooleans: ReadonlySet<string>,
): Record<string, unknown> {
  const out: Record<string, unknown> = {};
  for (const field of fields) {
    if (field.editable === false) {
      if (field.key in rawValues) out[field.key] = rawValues[field.key];
      continue;
    }
    const val = draft[field.key];
    if (field.type === "boolean") {
      if (typeof val === "boolean" || touchedBooleans.has(field.key)) {
        out[field.key] = Boolean(val);
      }
      continue;
    }
    if (field.type === "address") {
      if (hasAddressContent(val)) out[field.key] = val;
      continue;
    }
    if (field.type === "document") {
      if (Array.isArray(val)) {
        const ids = val.filter((x): x is string => typeof x === "string" && x.trim() !== "");
        if (ids.length > 0) out[field.key] = ids;
      } else if (typeof val === "string" && val.trim() !== "") {
        out[field.key] = val.trim();
      }
      continue;
    }
    if (field.type === "number") {
      if (typeof val === "number" && Number.isFinite(val)) {
        out[field.key] = val;
      } else if (typeof val === "string" && val.trim() !== "") {
        const parsed = Number(val.trim());
        if (Number.isFinite(parsed)) out[field.key] = parsed;
      }
      continue;
    }
    if (typeof val === "string" && val.trim() !== "") {
      out[field.key] = val;
    }
  }
  return out;
}

function normalizeSaveOutcome(res: FieldsBoxSaveResult): {
  ok: boolean;
  error?: string;
  fieldErrors?: Record<string, string>;
} {
  if (res === false) return { ok: false, error: "Could not save changes." };
  if (res && typeof res === "object" && "ok" in res) {
    return res;
  }
  return { ok: true };
}

function valueSignature(
  fields: readonly FieldsBoxField[],
  values: Record<string, unknown>,
): string {
  return JSON.stringify(fields.map((f) => [f.key, values[f.key] ?? null]));
}

function editFieldLabel(field: FieldsBoxField): string {
  if (!field.unit) return field.label;
  if (field.label.toLowerCase().includes(field.unit.toLowerCase())) return field.label;
  return `${field.label} (${field.unit})`;
}

/**
 * Shared Tideline details card displaying configured fields with type-aware
 * Unknown · Add behavior, inline FormShell autosave, and read-only support.
 */
export function FieldsBox({
  title,
  headingId,
  fields,
  values,
  status = "ready",
  loadingMessage = "Loading details…",
  emptyMessage = "No fields are configured.",
  errorMessage = "Details could not be loaded.",
  retryLabel = "Retry",
  onRetry,
  canEdit = false,
  readOnly = false,
  readOnlyNote,
  onSave,
  validate,
  embedded,
  idPrefix,
  recordKey,
  draftKey,
  documentCustomerUserId,
  documentHref,
  autosaveDelayMs = 800,
  editLabel = "Edit",
  onEdit,
  doneLabel = "Done",
  className,
}: FieldsBoxProps) {
  const reactId = useId();
  const effectiveIdPrefix = idPrefix ?? `fields-box-${reactId.replace(/:/g, "")}`;
  const rootRef = useRef<HTMLDivElement>(null);
  const fe = useFormErrors();
  const draftStore = useOptionalRecordDraftStore();
  const contextSlug = useContextSlug();
  const { draft: storedRecordDraft, setFieldDraft } = useRecordDraft(draftKey ?? null);

  const editable = Boolean(canEdit && !readOnly);
  const hasEditableFields = useMemo(
    () => editable && fields.some((field) => field.editable !== false),
    [editable, fields],
  );

  const initialFieldsDraft =
    draftKey &&
    (storedRecordDraft?.mooringFields?.dirty || storedRecordDraft?.mooringFields?.editing)
      ? storedRecordDraft.mooringFields
      : undefined;

  const [editing, setEditing] = useState(() => Boolean(initialFieldsDraft?.editing));
  const [docBusy, setDocBusy] = useState(false);
  const [committedValues, setCommittedValues] = useState<Record<string, unknown>>(() => ({
    ...values,
  }));
  const [draft, setDraft] = useState<Record<string, unknown>>(() => {
    const base = coerceFieldValues(fields, values);
    if (!initialFieldsDraft?.dirty) return base;
    const restored: Record<string, unknown> = { ...base };
    for (const field of fields) {
      if (field.key in initialFieldsDraft.values) {
        restored[field.key] = initialFieldsDraft.values[field.key];
      }
    }
    return restored;
  });
  const draftRef = useRef<Record<string, unknown>>(draft);
  draftRef.current = draft;
  const touchedBooleansRef = useRef<Set<string>>(
    new Set(initialFieldsDraft?.touchedBooleans ?? []),
  );
  const pendingFocusKeyRef = useRef<string | null>(null);
  const signature = valueSignature(fields, values);
  const prevSyncRef = useRef({ recordKey, draftKey, signature });
  const clearAllErrorsRef = useRef(fe.clearAll);
  clearAllErrorsRef.current = fe.clearAll;

  const validateDraft = useCallback((): boolean => {
    const serialized = serializeFieldValues(
      fields,
      draftRef.current,
      committedValues,
      touchedBooleansRef.current,
    );
    const nextErrors: Record<string, string> = {};
    for (const field of fields) {
      if (field.editable === false || !field.required) continue;
      if (field.type === "boolean") continue;
      const rawDraft = draftRef.current[field.key];
      const missing =
        field.type === "address"
          ? !hasCompleteRequiredAddress(rawDraft)
          : isFieldValueEmpty(field.type, rawDraft);
      if (missing) {
        nextErrors[field.key] = "This field is required.";
      }
    }
    if (validate) {
      Object.assign(nextErrors, validate(serialized));
    }
    if (Object.keys(nextErrors).length > 0) {
      for (const [key, msg] of Object.entries(nextErrors)) {
        fe.setFieldError(key, msg);
      }
      return false;
    }
    return true;
  }, [committedValues, fe, fields, validate]);

  const performSave = useCallback(async () => {
    clearAllErrorsRef.current();
    const serialized = serializeFieldValues(
      fields,
      draftRef.current,
      committedValues,
      touchedBooleansRef.current,
    );
    if (!onSave) {
      setCommittedValues((prev) => ({ ...prev, ...serialized }));
      if (draftKey) {
        setFieldDraft({ mooringFields: undefined });
      }
      return { ok: true };
    }
    const rawResult = await onSave(serialized);
    const outcome = normalizeSaveOutcome(rawResult);
    if (!outcome.ok) {
      if (outcome.fieldErrors) {
        for (const [rawKey, msg] of Object.entries(outcome.fieldErrors)) {
          const cleanKey = rawKey.startsWith("fieldValues.")
            ? rawKey.slice("fieldValues.".length)
            : rawKey.startsWith("field.")
              ? rawKey.slice("field.".length)
              : rawKey;
          fe.setFieldError(cleanKey, msg);
        }
      }
      return { ok: false, error: outcome.error ?? "Could not save changes." };
    }
    const nextCommitted: Record<string, unknown> = { ...committedValues };
    for (const field of fields) {
      if (field.editable === false) continue;
      if (field.key in serialized) {
        nextCommitted[field.key] = serialized[field.key];
      } else {
        delete nextCommitted[field.key];
      }
    }
    if (draftKey) {
      setFieldDraft({ mooringFields: undefined });
    }
    setCommittedValues(nextCommitted);
    return { ok: true };
  }, [committedValues, draftKey, fe, fields, onSave, setFieldDraft]);

  const autosave = useAutosave({
    save: performSave,
    validate: validateDraft,
    delayMs: autosaveDelayMs,
    enabled: hasEditableFields,
  });
  const resetAutosave = autosave.reset;

  useEffect(() => {
    const prev = prevSyncRef.current;
    const recordChanged = prev.recordKey !== recordKey || prev.draftKey !== draftKey;
    const valuesChanged = prev.signature !== signature;
    if (!recordChanged && !valuesChanged) return;
    prevSyncRef.current = { recordKey, draftKey, signature };

    setCommittedValues({ ...values });
    const activeFieldsDraft = draftKey
      ? draftStore?.getDraft(contextSlug, draftKey)?.mooringFields
      : undefined;

    if (recordChanged) {
      resetAutosave();
      clearAllErrorsRef.current();
      pendingFocusKeyRef.current = null;
      if (activeFieldsDraft && (activeFieldsDraft.dirty || activeFieldsDraft.editing)) {
        const base = coerceFieldValues(fields, values);
        const restored: Record<string, unknown> = { ...base };
        if (activeFieldsDraft.dirty) {
          for (const field of fields) {
            if (field.key in activeFieldsDraft.values) {
              restored[field.key] = activeFieldsDraft.values[field.key];
            }
          }
        }
        draftRef.current = restored;
        setDraft(restored);
        touchedBooleansRef.current = new Set(activeFieldsDraft.touchedBooleans ?? []);
        setEditing(activeFieldsDraft.editing);
        return;
      }
      const coerced = coerceFieldValues(fields, values);
      draftRef.current = coerced;
      setDraft(coerced);
      touchedBooleansRef.current = new Set();
      setEditing(false);
      return;
    }

    if (activeFieldsDraft?.dirty) {
      const base = coerceFieldValues(fields, values);
      const merged: Record<string, unknown> = { ...base };
      for (const field of fields) {
        if (field.key in activeFieldsDraft.values) {
          merged[field.key] = activeFieldsDraft.values[field.key];
        }
      }
      draftRef.current = merged;
      setDraft(merged);
      touchedBooleansRef.current = new Set(activeFieldsDraft.touchedBooleans ?? []);
      setEditing(activeFieldsDraft.editing);
      return;
    }

    const coerced = coerceFieldValues(fields, values);
    draftRef.current = coerced;
    setDraft(coerced);
    touchedBooleansRef.current = new Set();
    clearAllErrorsRef.current();
  }, [contextSlug, draftKey, draftStore, fields, recordKey, resetAutosave, signature, values]);

  useEffect(() => {
    if (status === "ready" && !hasEditableFields && editing) {
      setEditing(false);
      pendingFocusKeyRef.current = null;
      resetAutosave();
    }
  }, [editing, hasEditableFields, resetAutosave, status]);

  useEffect(() => {
    if (!editing || !pendingFocusKeyRef.current) return;
    const targetKey = pendingFocusKeyRef.current;
    pendingFocusKeyRef.current = null;
    const targetField = fields.find((f) => f.key === targetKey);
    const inputId =
      targetField?.type === "address"
        ? `${effectiveIdPrefix}-${targetKey}-street`
        : `${effectiveIdPrefix}-${targetKey}`;
    const el = rootRef.current?.querySelector<HTMLElement>(`[id="${inputId}"]`);
    el?.focus();
  }, [editing, effectiveIdPrefix, fields]);

  const startEditing = useCallback(
    (focusFieldKey?: string) => {
      if (!hasEditableFields) return;
      fe.clearAll();
      autosave.reset();
      const coerced = coerceFieldValues(fields, committedValues);
      draftRef.current = coerced;
      setDraft(coerced);
      touchedBooleansRef.current = new Set();
      pendingFocusKeyRef.current = focusFieldKey ?? null;
      setEditing(true);
      if (draftKey) {
        setFieldDraft({
          mooringFields: {
            editing: true,
            values: coerced,
            touchedBooleans: [],
            dirty: false,
          },
        });
      }
    },
    [autosave, committedValues, draftKey, fe, fields, hasEditableFields, setFieldDraft],
  );

  const handleDone = useCallback(async () => {
    if (docBusy) return;
    const ok = await autosave.flush();
    if (ok) {
      setEditing(false);
      pendingFocusKeyRef.current = null;
      if (draftKey) {
        setFieldDraft({ mooringFields: undefined });
      }
    }
  }, [autosave, docBusy, draftKey, setFieldDraft]);

  const resolveDocumentHref = useCallback(
    (docId: string, field: FieldsBoxField) => {
      if (documentHref) return documentHref(docId, field);
      return apiPath(`/documents/${docId}`);
    },
    [documentHref],
  );

  const cardStatus =
    status === "ready" && fields.length === 0 ? "empty" : status;

  const headerAction =
    cardStatus === "ready" && hasEditableFields ? (
      editing ? (
        <button
          type="button"
          onClick={() => void handleDone()}
          disabled={docBusy}
          className={ACTION_BUTTON_CLASS}
        >
          {doneLabel}
        </button>
      ) : (
        <button
          type="button"
          onClick={() => (onEdit ? onEdit() : startEditing())}
          className={ACTION_BUTTON_CLASS}
        >
          {editLabel}
        </button>
      )
    ) : undefined;

  const renderReadOnlyValue = (field: FieldsBoxField, value: unknown) => {
    const empty = isFieldValueEmpty(field.type, value);
    const canAddField = hasEditableFields && field.editable !== false;

    if (empty) {
      return (
        <span className="inline-flex flex-wrap items-center gap-1.5 text-tideline-slate">
          <span>Unknown</span>
          {canAddField && (
            <>
              <span aria-hidden="true">·</span>
              <button
                type="button"
                aria-label={`Add ${field.label}`}
                onClick={() => startEditing(field.key)}
                className={ADD_BUTTON_CLASS}
              >
                Add
              </button>
            </>
          )}
        </span>
      );
    }

    if (field.staffText && typeof value === "string") {
      return <span className="whitespace-pre-wrap font-medium text-tideline-abyss"><MentionText text={value} /></span>;
    }

    if (field.formatValue) {
      return (
        <span
          className={[
            "font-medium text-tideline-abyss",
            field.mono ? "tideline-mono" : "",
            field.tabular ? "tideline-tabular" : "",
          ]
            .filter(Boolean)
            .join(" ")}
        >
          {field.formatValue(value)}
        </span>
      );
    }

    if (field.type === "document") {
      const docs = extractDocumentItems(value);
      return (
        <ul className="space-y-1">
          {docs.map((doc, index) => {
            const label =
              doc.name ??
              field.documentNames?.[doc.id] ??
              (docs.length > 1 ? `Document ${index + 1}` : "View document");
            const href = doc.href ?? resolveDocumentHref(doc.id, field);
            return (
              <li key={`${doc.id}-${index}`}>
                <a
                  href={href}
                  target="_blank"
                  rel="noopener noreferrer"
                  className={DOCUMENT_LINK_CLASS}
                >
                  {label}
                </a>
              </li>
            );
          })}
        </ul>
      );
    }

    const useMono = field.mono ?? DEFAULT_MONO_KEYS.has(field.key);
    const useTabular =
      field.tabular ?? (field.type === "number" || field.type === "date" || field.key === "phone");

    return (
      <span
        className={[
          "font-medium text-tideline-abyss",
          useMono ? "tideline-mono" : "",
          useTabular ? "tideline-tabular" : "",
        ]
          .filter(Boolean)
          .join(" ")}
      >
        {formatFieldValue(field, value)}
      </span>
    );
  };

  return (
    <div
      ref={rootRef}
      className={["tideline-surface tideline-type rounded-xl", className]
        .filter(Boolean)
        .join(" ")}
    >
      <DetailsCard
        headingId={headingId}
        title={title}
        action={headerAction}
        status={cardStatus}
        loadingMessage={loadingMessage}
        emptyMessage={emptyMessage}
        errorMessage={errorMessage}
        retryLabel={retryLabel}
        onRetry={onRetry}
      >
        {editing && hasEditableFields ? (
          <FormShell
            embedded={embedded}
            onSubmit={(e) => {
              e?.preventDefault();
              void autosave.flush();
            }}
            className={EDIT_WRAPPER_CLASS}
          >
            <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
              {fields.map((field) => {
                const spanFull =
                  field.fullWidth ||
                  field.type === "address" ||
                  field.type === "document" ||
                  field.type === "textarea";
                const colClass = spanFull ? "min-w-0 sm:col-span-2" : "min-w-0";

                if (field.editable === false) {
                  return (
                    <div key={field.key} className={colClass}>
                      <div
                        className={[
                          "text-xs font-medium text-tideline-muted",
                          field.labelMono ? "tideline-mono" : "",
                        ]
                          .filter(Boolean)
                          .join(" ")}
                      >
                        {field.label}
                      </div>
                      <div className="mt-1 min-w-0 wrap-anywhere">
                        {renderReadOnlyValue(field, committedValues[field.key])}
                      </div>
                    </div>
                  );
                }

                const dynField: DynField = {
                  key: field.key,
                  label: editFieldLabel(field),
                  type: field.type,
                  required: field.required,
                  options: field.options,
                  config: field.config,
                  staffText: field.staffText,
                };
                const discrete = isDiscreteField(field.type);

                return (
                  <div key={field.key} className={colClass} data-edit-field={field.key}>
                    <DynamicField
                      field={dynField}
                      value={draft[field.key]}
                      onChange={(nextValue) => {
                        fe.clearField(field.key);
                        if (field.type === "boolean") {
                          touchedBooleansRef.current.add(field.key);
                        }
                        const nextDraft = { ...draftRef.current, [field.key]: nextValue };
                        draftRef.current = nextDraft;
                        setDraft(nextDraft);
                        if (draftKey) {
                          setFieldDraft({
                            mooringFields: {
                              editing: true,
                              values: nextDraft,
                              touchedBooleans: Array.from(touchedBooleansRef.current),
                              dirty: true,
                            },
                          });
                        }
                        if (discrete) {
                          void autosave.saveNow();
                        } else {
                          autosave.schedule();
                        }
                      }}
                      onBlur={discrete ? undefined : () => void autosave.flush()}
                      error={fe.errors[field.key]}
                      idPrefix={effectiveIdPrefix}
                      documentCustomerUserId={documentCustomerUserId}
                      onDocumentBusyChange={
                        field.type === "document" ? setDocBusy : undefined
                      }
                    />
                  </div>
                );
              })}
            </div>

            <div className="flex flex-wrap items-center justify-between gap-2 border-t border-tideline-line pt-3 [&_button]:min-h-11 sm:[&_button]:min-h-7">
              <SaveStatus
                status={autosave.status}
                error={autosave.error}
                onRetry={() => void autosave.retry()}
                className="text-tideline-slate"
              />
            </div>
          </FormShell>
        ) : (
          <div className="space-y-3">
            {!hasEditableFields && readOnlyNote && (
              <p className="text-xs text-tideline-slate">{readOnlyNote}</p>
            )}
            <dl className="grid grid-cols-1 gap-x-4 gap-y-3.5 sm:grid-cols-2">
              {fields.map((field) => {
                const spanFull =
                  field.fullWidth ||
                  field.type === "address" ||
                  field.type === "document" ||
                  field.type === "textarea";
                return (
                  <div
                    key={field.key}
                    data-field-key={field.key}
                    className={spanFull ? "min-w-0 sm:col-span-2" : "min-w-0"}
                  >
                    <dt
                      className={[
                        "text-xs font-medium text-tideline-muted",
                        field.labelMono ? "tideline-mono" : "",
                      ]
                        .filter(Boolean)
                        .join(" ")}
                    >
                      {field.label}
                    </dt>
                    <dd className="mt-0.5 min-w-0 wrap-anywhere text-[13.5px] leading-[1.45]">
                      {renderReadOnlyValue(field, committedValues[field.key])}
                    </dd>
                  </div>
                );
              })}
            </dl>
          </div>
        )}
      </DetailsCard>
    </div>
  );
}
