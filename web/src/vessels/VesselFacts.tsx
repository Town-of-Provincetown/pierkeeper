import { useMemo } from "react";
import type { components } from "@harbor/core";
import { api } from "../auth/csrf";
import { effRequired, effVisible } from "../account/VesselForm";
import { serverField, serverMessage } from "../lib/apiCall";
import { apiPath } from "../lib/appBase";
import {
  FieldsBox,
  isFieldValueEmpty,
  type FieldsBoxField,
  type FieldsBoxFieldKind,
  type FieldsBoxSaveResult,
} from "../tideline/FieldsBox";
import type { DocumentConfig } from "../ui/DocumentField";
import { vesselFieldLabel } from "./VesselHeader";
import type { VesselMode } from "./photoUrl";

type Vessel = components["schemas"]["Vessel"];
type AdminVessel = components["schemas"]["AdminVessel"];
type VesselType = components["schemas"]["VesselType"];

const TYPE_KEY = "__vessel_type__";
const LENGTH_KEY = "__length_ft__";
const COMMERCIAL_KEY = "__commercial__";

const MONO_KEYS = new Set([
  "documentation_number",
  "registration_number",
  "hull_id",
  "serial_number",
  "town_permit_number",
]);

function inferFieldType(value: unknown): FieldsBoxFieldKind {
  if (typeof value === "boolean") return "boolean";
  if (typeof value === "number") return "number";
  return "text";
}

function normalizeSchemaFieldType(
  rawType: string | undefined,
  value: unknown,
): FieldsBoxFieldKind {
  switch (rawType) {
    case "text":
    case "number":
    case "date":
    case "select":
    case "boolean":
    case "address":
    case "document":
      return rawType;
    default:
      return inferFieldType(value);
  }
}

export function VesselFacts({
  vessel,
  type,
  mode = "admin",
  onSaved,
  onEdit,
}: {
  vessel: Vessel | AdminVessel;
  type?: VesselType;
  mode?: VesselMode;
  onSaved?: (saved?: Vessel) => void;
  onEdit?: () => void;
}) {
  const asAdmin = mode === "admin";
  const ownerUnknown = asAdmin && !(vessel as AdminVessel).userId;

  const { fields, values, configuredKeys } = useMemo(() => {
    const rawValues = vessel.fieldValues ?? {};
    const list: FieldsBoxField[] = [
      {
        key: TYPE_KEY,
        label: "Type",
        type: "text",
        editable: false,
      },
      {
        key: LENGTH_KEY,
        label: "Length",
        type: "number",
        unit: "ft",
        required: true,
        tabular: true,
      },
      {
        key: COMMERCIAL_KEY,
        label: "Commercial",
        type: "boolean",
      },
    ];

    const seen = new Set<string>();
    const editableConfigured = new Set<string>();

    for (const f of type?.fields ?? []) {
      const visible = !f.show || effVisible(f.show, vessel.commercial);
      if (!visible) continue;
      if (ownerUnknown && f.type === "document" && isFieldValueEmpty("document", rawValues[f.key])) {
        continue;
      }
      seen.add(f.key);
      editableConfigured.add(f.key);
      const fieldType = normalizeSchemaFieldType(f.type, rawValues[f.key]);
      list.push({
        key: f.key,
        label: f.label || vesselFieldLabel(type, f.key),
        type: fieldType,
        required: effRequired(f.requirement ?? "optional", vessel.commercial, f.requiredCommercialOnly),
        options: f.options,
        config: f.config as DocumentConfig | undefined,
        mono: MONO_KEYS.has(f.key),
      });
    }

    for (const [key, value] of Object.entries(rawValues)) {
      if (seen.has(key)) continue;
      seen.add(key);
      list.push({
        key,
        label: vesselFieldLabel(type, key),
        type: inferFieldType(value),
        editable: false,
        mono: MONO_KEYS.has(key),
      });
    }

    const mappedValues: Record<string, unknown> = {
      [TYPE_KEY]: vessel.typeName,
      [LENGTH_KEY]: vessel.lengthFt,
      [COMMERCIAL_KEY]: vessel.commercial,
      ...rawValues,
    };

    return { fields: list, values: mappedValues, configuredKeys: editableConfigured };
  }, [ownerUnknown, type, vessel]);

  const readOnlyNote = ownerUnknown
    ? "No owner is assigned. Vessel details cannot be edited here."
    : undefined;

  async function handleSave(serialized: Record<string, unknown>): Promise<FieldsBoxSaveResult> {
    const nextLength =
      typeof serialized[LENGTH_KEY] === "number" && serialized[LENGTH_KEY] > 0
        ? serialized[LENGTH_KEY]
        : vessel.lengthFt;
    const nextCommercial =
      typeof serialized[COMMERCIAL_KEY] === "boolean"
        ? serialized[COMMERCIAL_KEY]
        : vessel.commercial;

    const visibleKeys = type
      ? new Set(
          type.fields
            .filter((f) => !f.show || effVisible(f.show, nextCommercial))
            .map((f) => f.key),
        )
      : configuredKeys;

    const nextFieldValues: Record<string, unknown> = {};
    for (const key of visibleKeys) {
      if (key in serialized) {
        nextFieldValues[key] = serialized[key];
      }
    }

    try {
      const res = await api.PUT("/vessels/{id}", {
        params: { path: { id: vessel.id } },
        body: {
          vesselTypeId: vessel.vesselTypeId,
          name: vessel.name,
          lengthFt: nextLength,
          commercial: nextCommercial,
          insurancePolicyId: vessel.insurancePolicyId ?? null,
          fieldValues: nextFieldValues,
        },
      });
      if (!res.response.ok) {
        const rawField = serverField(res.error);
        const message = serverMessage(res.error);
        const mappedField =
          rawField === "length"
            ? LENGTH_KEY
            : rawField?.startsWith("field.")
              ? rawField.slice("field.".length)
              : rawField;
        return {
          ok: false,
          error: message ?? "Could not save vessel details.",
          fieldErrors: mappedField && message ? { [mappedField]: message } : undefined,
        };
      }
      onSaved?.(res.data);
      return { ok: true };
    } catch {
      return { ok: false, error: "Could not save vessel details." };
    }
  }

  return (
    <FieldsBox
      title="Vessel details"
      headingId="vessel-details-heading"
      fields={fields}
      values={values}
      canEdit={!asAdmin}
      readOnly={asAdmin}
      readOnlyNote={readOnlyNote}
      idPrefix="vessel-field"
      recordKey={vessel.id}
      editLabel="Edit vessel details"
      onEdit={onEdit}
      documentHref={asAdmin ? (docId) => apiPath(`/admin/documents/${docId}`) : undefined}
      validate={(serialized) => {
        const errs: Record<string, string> = {};
        const len = serialized[LENGTH_KEY];
        if (typeof len !== "number" || !Number.isFinite(len) || len <= 0) {
          errs[LENGTH_KEY] = "Length (ft) is required and must be greater than 0.";
        }
        return errs;
      }}
      onSave={asAdmin ? undefined : handleSave}
    />
  );
}
