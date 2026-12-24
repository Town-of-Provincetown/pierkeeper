import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import type { components } from "@harbor/core";
import { api } from "../auth/csrf";
import { serverField, serverMessage } from "../lib/apiCall";
import {
  FieldsBox,
  type FieldsBoxField,
  type FieldsBoxFieldKind,
  type FieldsBoxSaveResult,
} from "../tideline/FieldsBox";
import { useDetailsCapabilities } from "../tideline/StateBanner";

export type MooringFieldDefinition = components["schemas"]["MooringFieldDefinition"];
type Mooring = components["schemas"]["Mooring"];

const SUPPORTED_FIELD_TYPES = new Set<FieldsBoxFieldKind>([
  "text",
  "textarea",
  "number",
  "boolean",
  "select",
  "date",
]);

function normalizeFieldType(raw: string): FieldsBoxFieldKind {
  return SUPPORTED_FIELD_TYPES.has(raw as FieldsBoxFieldKind)
    ? (raw as FieldsBoxFieldKind)
    : "text";
}

function inferFallbackFieldType(value: unknown): FieldsBoxFieldKind {
  if (typeof value === "boolean") return "boolean";
  if (typeof value === "number") return "number";
  return "text";
}

/**
 * Convert active mooring field definitions and any unconfigured saved keys
 * into ordered FieldsBoxField descriptors.
 */
export function buildMooringFields(
  definitions: readonly MooringFieldDefinition[],
  fieldValues: Record<string, unknown>,
): FieldsBoxField[] {
  const activeDefs = definitions
    .filter((def) => !def.archived)
    .slice()
    .sort((a, b) => {
      if (a.sortOrder !== b.sortOrder) return a.sortOrder - b.sortOrder;
      const keyCmp = a.key.localeCompare(b.key);
      if (keyCmp !== 0) return keyCmp;
      return a.id.localeCompare(b.id);
    });

  const configuredKeys = new Set<string>();
  const fields: FieldsBoxField[] = activeDefs.map((def) => {
    configuredKeys.add(def.key);
    const kind = normalizeFieldType(def.fieldType);
    return {
      key: def.key,
      label: def.label,
      type: kind,
      required: def.required,
      options: kind === "select" ? def.options : undefined,
      tabular: kind === "number" || kind === "date",
      fullWidth: kind === "textarea",
      staffText: kind === "textarea",
    };
  });

  for (const [key, value] of Object.entries(fieldValues)) {
    if (configuredKeys.has(key)) continue;
    const kind = inferFallbackFieldType(value);
    fields.push({
      key,
      label: key,
      labelMono: true,
      type: kind,
      editable: false,
      tabular: kind === "number",
    });
  }

  return fields;
}

/**
 * Map a server ErrorResponse { message, field } onto FieldsBox inline field errors
 * without discarding unsaved draft values.
 */
export function mapMooringFieldError(
  error: unknown,
  fields: readonly FieldsBoxField[],
): { message: string; fieldErrors?: Record<string, string> } {
  const message = serverMessage(error) ?? "Could not save mooring fields.";
  const rawField = serverField(error);
  if (!rawField) return { message };

  const cleanField = rawField.startsWith("fieldValues.")
    ? rawField.slice("fieldValues.".length)
    : rawField.startsWith("field.")
      ? rawField.slice("field.".length)
      : rawField;

  if (cleanField && cleanField !== "fieldValues" && fields.some((f) => f.key === cleanField)) {
    return { message, fieldErrors: { [cleanField]: message } };
  }
  return { message };
}

export interface MooringFieldsProps {
  /** Mooring record whose custom fieldValues are displayed and edited. */
  mooring: Pick<Mooring, "id" | "fieldValues" | "removedAt">;
  /** Optional preloaded definitions; fetches /admin/mooring-field-definitions when omitted. */
  definitions?: readonly MooringFieldDefinition[];
  /** Override Admin editability (defaults to town Admin on active moorings). */
  canEdit?: boolean;
  /** Force read-only mode even when canEdit is true. */
  readOnly?: boolean;
  /** Set true when rendered inside an outer <form>. */
  embedded?: boolean;
  /** Optional autosave debounce override in milliseconds. */
  autosaveDelayMs?: number;
  /** Notifies parent after PUT /admin/moorings/{id} saves fieldValues. */
  onSaved?: (fieldValues: Record<string, unknown>) => void;
}

/**
 * MooringFields adapts configured mooring field definitions (#196) and
 * PUT /admin/moorings/{id} updates onto the shared Tideline FieldsBox (#171).
 */
export function MooringFields({
  mooring,
  definitions: definitionsProp,
  canEdit,
  readOnly = false,
  embedded,
  autosaveDelayMs,
  onSaved,
}: MooringFieldsProps) {
  const capabilities = useDetailsCapabilities();
  const [loadedDefs, setLoadedDefs] = useState<MooringFieldDefinition[]>([]);
  const [loadState, setLoadState] = useState<"loading" | "ready" | "error">(
    definitionsProp !== undefined ? "ready" : "loading",
  );
  const [forbiddenDefs, setForbiddenDefs] = useState(false);
  const loadVersion = useRef(0);

  const loadDefinitions = useCallback(async () => {
    if (definitionsProp !== undefined) return;
    const version = ++loadVersion.current;
    setLoadState("loading");
    setForbiddenDefs(false);
    try {
      const res = await api.GET("/admin/mooring-field-definitions");
      if (version !== loadVersion.current) return;
      if (res.response.status === 401 || res.response.status === 403) {
        setLoadedDefs([]);
        setForbiddenDefs(true);
        setLoadState("ready");
        return;
      }
      if (!res.response.ok || !Array.isArray(res.data)) {
        setLoadState("error");
        return;
      }
      setLoadedDefs(res.data);
      setLoadState("ready");
    } catch {
      if (version === loadVersion.current) {
        setLoadState("error");
      }
    }
  }, [definitionsProp]);

  useEffect(() => {
    if (definitionsProp !== undefined) {
      setLoadState("ready");
      setForbiddenDefs(false);
      return;
    }
    void loadDefinitions();
    return () => {
      ++loadVersion.current;
    };
  }, [definitionsProp, loadDefinitions]);

  const activeDefinitions = definitionsProp ?? loadedDefs;
  const values = useMemo(
    () => (mooring.fieldValues ?? {}) as Record<string, unknown>,
    [mooring.fieldValues],
  );
  const fields = useMemo(
    () => buildMooringFields(activeDefinitions, values),
    [activeDefinitions, values],
  );

  const effectiveCanEdit = (canEdit ?? capabilities.isTownAdmin) && !mooring.removedAt && !forbiddenDefs;

  const handleSave = useCallback(
    async (nextValues: Record<string, unknown>): Promise<FieldsBoxSaveResult> => {
      try {
        const res = await api.PUT("/admin/moorings/{id}", {
          params: { path: { id: mooring.id } },
          body: { fieldValues: nextValues },
        });
        if (!res.response.ok) {
          const mapped = mapMooringFieldError(res.error, fields);
          return {
            ok: false,
            error: mapped.message,
            fieldErrors: mapped.fieldErrors,
          };
        }
        onSaved?.(nextValues);
        return { ok: true };
      } catch {
        return { ok: false, error: "Could not save mooring fields." };
      }
    },
    [fields, mooring.id, onSaved],
  );

  return (
    <FieldsBox
      title="Custom fields"
      fields={fields}
      values={values}
      status={loadState}
      loadingMessage="Loading custom fields…"
      emptyMessage="No custom fields recorded."
      errorMessage="Custom fields could not be loaded."
      retryLabel="Try again"
      onRetry={() => void loadDefinitions()}
      canEdit={effectiveCanEdit}
      readOnly={readOnly}
      embedded={embedded}
      idPrefix="mooring-field"
      recordKey={mooring.id}
      draftKey={`mooring:${mooring.id}`}
      autosaveDelayMs={autosaveDelayMs}
      onSave={handleSave}
    />
  );
}
