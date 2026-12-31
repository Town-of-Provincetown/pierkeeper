import type { ReactNode, Ref } from "react";
import type { components } from "@harbor/core";
import { Button } from "../ui/Button";
import { formatValue, humanizeKey } from "../people/display";
import { distinctVerifiedRoleNames } from "../people/VesselCard";
import {
  FactsBox,
  type FactsBoxContact,
  type FactsBoxFact,
  type FactsBoxStatusItem,
} from "../tideline/FactsBox";

type Vessel = components["schemas"]["Vessel"];
type VesselType = components["schemas"]["VesselType"];

export function vesselFieldLabel(type: VesselType | undefined, key: string): string {
  return type?.fields.find((field) => field.key === key)?.label || humanizeKey(key);
}

/**
 * Vessel overview header backed by the shared Tideline FactsBox component.
 */
export function VesselHeader({
  vessel,
  type,
  photo,
  owner,
  contacts,
  summaries,
  statusGlyphs,
  locationPreview,
  onAddPhotos,
  addPhotosRef,
}: {
  vessel: Vessel;
  type?: VesselType;
  photo: ReactNode;
  owner?: ReactNode;
  contacts?: readonly FactsBoxContact[];
  summaries?: ReactNode;
  statusGlyphs?: readonly FactsBoxStatusItem[];
  locationPreview?: ReactNode;
  onAddPhotos: (invoker: HTMLButtonElement) => void;
  addPhotosRef?: Ref<HTMLButtonElement>;
}) {
  const values = vessel.fieldValues;
  const description = [values.make, values.model, values.year]
    .filter((value) => value != null && value !== "")
    .map(formatValue)
    .join(" · ");
  const identifiers = ["documentation_number", "registration_number", "hull_id", "serial_number"].filter(
    (key) => values[key] != null && values[key] !== "",
  );
  const facts: FactsBoxFact[] = identifiers.map((key) => ({
    key,
    label: `${vesselFieldLabel(type, key)}:`,
    value: formatValue(values[key]),
    mono: true,
  }));
  const roleBadges = distinctVerifiedRoleNames(vessel.roles);

  return (
    <FactsBox
      ariaLabel="Vessel overview"
      title={vessel.name || "(unnamed)"}
      photo={photo}
      photoAction={
        <Button
          ref={addPhotosRef}
          type="button"
          variant="secondary"
          aria-haspopup="dialog"
          className="inline-flex min-h-10 items-center justify-center gap-2 whitespace-nowrap border-tideline-line bg-tideline-paper text-sm font-medium text-tideline-abyss hover:bg-tideline-fog focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta"
          onClick={(event) => onAddPhotos(event.currentTarget)}
        >
          <svg
            viewBox="0 0 24 24"
            className="h-4 w-4 shrink-0"
            fill="none"
            stroke="currentColor"
            strokeWidth="2"
            aria-hidden="true"
          >
            <path d="M12 5v14M5 12h14" />
          </svg>
          Add photos
        </Button>
      }
      subtitle={
        <div className="flex flex-wrap items-center gap-2">
          <span className="tideline-tabular">
            {vessel.typeName} · {vessel.lengthFt} ft
          </span>
          {roleBadges.map((role) => (
            <span
              key={role}
              className="inline-flex items-center rounded-full border border-tideline-line bg-tideline-fog px-2.5 py-0.5 text-xs font-medium text-tideline-abyss"
            >
              {role}
            </span>
          ))}
          {vessel.commercial && (
            <span className="inline-flex rounded-full bg-amber-100 px-2 py-0.5 text-xs font-medium text-amber-800">
              Commercial
            </span>
          )}
        </div>
      }
      summary={description || undefined}
      facts={facts}
      contacts={contacts}
      contactSlot={owner}
      statusGlyphs={statusGlyphs}
      summarySlot={summaries}
      chart={locationPreview}
    />
  );
}
