import { initialsOf } from "../people/PersonAvatar";
import { BOAT_PATH } from "../vessels/VesselAvatar";

export type LinkedKind = "person" | "vessel";

const PERSON_PATH = "M12 12a4.5 4.5 0 1 0 0-9 4.5 4.5 0 0 0 0 9zm0 2c-4.4 0-8 2.5-8 5.5V21h16v-1.5c0-3-3.6-5.5-8-5.5z";

/** A small boat or a small person, in the color of the text. The words beside it tell the same. */
export function RecordIcon({ kind, className }: { kind: LinkedKind; className?: string }) {
  return (
    <svg viewBox="0 0 24 24" fill="currentColor" aria-hidden="true" focusable="false" className={className} data-record-icon={kind}>
      <path d={kind === "vessel" ? BOAT_PATH : PERSON_PATH} />
    </svg>
  );
}

/** The start of a row in a mixed list: a boat in a blue square, or initials in a dark circle. */
export function RecordTile({ kind, name }: { kind: LinkedKind; name: string }) {
  return kind === "vessel" ? (
    <span aria-hidden="true" className="flex h-8 w-8 shrink-0 items-center justify-center rounded-md bg-tideline-shoal text-tideline-abyss" data-record-tile="vessel">
      <RecordIcon kind="vessel" className="h-5 w-5" />
    </span>
  ) : (
    // The initials are not text of the row, so a screen reader and a copy leave them out.
    <span aria-hidden="true" className="flex h-8 w-8 shrink-0 items-center justify-center rounded-full bg-tideline-slate text-xs font-semibold text-white" data-record-tile="person">
      {initialsOf(name)}
    </span>
  );
}
