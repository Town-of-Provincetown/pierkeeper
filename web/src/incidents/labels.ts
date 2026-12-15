import type { TidelineState } from "../tideline/StateGlyph";
import type { IncidentStatus, IncidentType, LogEntryType } from "./types";

export const ENTRY_TYPES: readonly { value: LogEntryType; label: string }[] = [
  { value: "observation", label: "Observation" },
  { value: "patrol", label: "Patrol" },
  { value: "assist", label: "Assist" },
  { value: "enforcement", label: "Enforcement" },
  { value: "maintenance", label: "Maintenance" },
  { value: "other", label: "Other" },
];

export const INCIDENT_TYPES: readonly { value: IncidentType; label: string }[] = [
  { value: "navigation", label: "Navigation hazard" },
  { value: "grounding", label: "Grounding" },
  { value: "collision", label: "Collision or allision" },
  { value: "mooring", label: "Mooring or gear failure" },
  { value: "salvage_debris", label: "Salvage or debris" },
  { value: "assist", label: "Boater assist or tow" },
  { value: "enforcement", label: "Violation or enforcement" },
  { value: "medical", label: "Medical or rescue" },
  { value: "environmental", label: "Environmental or fuel spill" },
  { value: "weather", label: "Storm or weather" },
  { value: "property_damage", label: "Property damage" },
  { value: "theft_vandalism", label: "Theft or vandalism" },
  { value: "patrol", label: "Patrol incident" },
  { value: "other", label: "Other" },
];

export const INCIDENT_STATUSES: readonly { value: IncidentStatus; label: string }[] = [
  { value: "draft", label: "Draft" },
  { value: "open", label: "Open" },
  { value: "filed", label: "Filed" },
  { value: "closed", label: "Closed" },
];

export function entryTypeLabel(value: string): string {
  return ENTRY_TYPES.find((item) => item.value === value)?.label ?? value;
}

export function incidentTypeLabel(value: string): string {
  return INCIDENT_TYPES.find((item) => item.value === value)?.label ?? value;
}

export function incidentStatusLabel(value: string): string {
  return INCIDENT_STATUSES.find((item) => item.value === value)?.label ?? value;
}

export function incidentTidelineState(status: string): TidelineState {
  switch (status) {
    case "filed":
      return "held";
    case "open":
      return "asked_for";
    case "closed":
      return "in_grace";
    default:
      return "open";
  }
}

export function formatDateTime(iso?: string | null): string {
  if (!iso) return "—";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  return d.toLocaleString(undefined, {
    month: "short",
    day: "numeric",
    year: "numeric",
    hour: "numeric",
    minute: "2-digit",
  });
}

export function toDatetimeLocal(iso?: string | null): string {
  if (!iso) return "";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return "";
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

export function fromDatetimeLocal(value: string): string | null {
  const trimmed = value.trim();
  if (!trimmed) return null;
  const d = new Date(trimmed);
  if (Number.isNaN(d.getTime())) return null;
  return d.toISOString();
}

export function formatFileSize(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${Math.round(bytes / 1024)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
}
