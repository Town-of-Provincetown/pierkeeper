import { useState } from "react";
import { Link } from "react-router";
import type { components } from "@harbor/core";
import { Card } from "../ui/Card";
import { DetailRow } from "../ui/DetailRow";
import { formatDay } from "../lib/format";
import { StateGlyph } from "../tideline/StateGlyph";
import { VesselAvatar } from "../vessels/VesselAvatar";
import { ProfilePhotoPicker } from "../vessels/ProfilePhotoPicker";
import { vesselPagePath, type VesselMode } from "../vessels/photoUrl";
import { InsuranceSummary, type InsuranceLike } from "./InsuranceSummary";
import { formatValue, humanizeKey } from "./display";

export type VesselRoleEntry = components["schemas"]["VesselRoleEntry"];
export type VesselTenderLink = components["schemas"]["VesselRoleEntry"] extends never
  ? never
  : components["schemas"]["VesselTenderLink"];
export type VesselTenderLinks = components["schemas"]["VesselTenderLinks"];
export type VesselTenderLinkSourceKind =
  components["schemas"]["VesselTenderLinkSourceKind"];

// The fields every vessel shape shares (a person's vessel, and the vessel on a permit record).
export type VesselLike = {
  id: string;
  name: string;
  typeName: string;
  lengthFt: number;
  commercial: boolean;
  fieldValues?: Record<string, unknown> | null;
  heroPhotoId?: string | null;
  removedAt?: string | null;
  roles?: VesselRoleEntry[];
};

const MONO_FIELD_KEYS = new Set([
  "registration_number",
  "town_permit_number",
  "hull_id",
  "documentation_number",
  "serial_number",
  "uscg_number",
]);

const TENDER_SOURCE_LABELS: Record<VesselTenderLinkSourceKind, string> = {
  staff_entry: "Staff entry",
  application: "Application",
  document_evidence: "Document evidence",
  import_migration: "Import migration",
  self_service: "Self-service",
};

/** Verified Manager and Associate role entries only. Owner is never returned. */
export function verifiedVesselRoles(
  roles?: readonly VesselRoleEntry[] | null,
): VesselRoleEntry[] {
  if (!roles?.length) return [];
  return roles.filter(
    (entry) =>
      entry.verified === true &&
      (entry.role === "Manager" || entry.role === "Associate"),
  );
}

/** Distinct verified role names (Manager, Associate), preserving order. */
export function distinctVerifiedRoleNames(
  roles?: readonly VesselRoleEntry[] | null,
): ("Manager" | "Associate")[] {
  const seen = new Set<"Manager" | "Associate">();
  for (const entry of verifiedVesselRoles(roles)) {
    seen.add(entry.role);
  }
  return [...seen];
}

/** Human-readable label for a tender link sourceKind. */
export function tenderSourceLabel(sourceKind: string): string {
  if (Object.hasOwn(TENDER_SOURCE_LABELS, sourceKind)) {
    return TENDER_SOURCE_LABELS[sourceKind as VesselTenderLinkSourceKind];
  }
  return humanizeKey(sourceKind);
}

/** Format start and optional end timestamps as calendar days for tender links. */
export function formatTenderDates(
  startAt: string,
  endAt?: string | null,
): string {
  const startDay = formatDay(startAt.slice(0, 10)) || "—";
  if (endAt) {
    const endDay = formatDay(endAt.slice(0, 10)) || "—";
    return `${startDay} – ${endDay}`;
  }
  return `Since ${startDay}`;
}

/** Whether a tender link target vessel should render as an accessible navigation link. */
export function canLinkTenderTarget(params: {
  mode: VesselMode;
  active: boolean;
  targetId?: string | null;
  targetRemovedAt?: string | null;
  accessibleVesselIds?: ReadonlySet<string>;
  inaccessibleVesselIds?: ReadonlySet<string>;
}): boolean {
  if (params.mode !== "admin") return false;
  if (!params.active) return false;
  if (!params.targetId) return false;
  if (params.targetRemovedAt) return false;
  if (params.inaccessibleVesselIds?.has(params.targetId)) return false;
  if (
    params.accessibleVesselIds &&
    !params.accessibleVesselIds.has(params.targetId)
  ) {
    return false;
  }
  return true;
}

// The state registration, USCG documentation and town-permit numbers, when the vessel has them.
function vesselRef(v: VesselLike): string | null {
  const fv = (v.fieldValues ?? {}) as Record<string, unknown>;
  const parts: string[] = [];
  if (typeof fv.registration_number === "string" && fv.registration_number) {
    parts.push(`Reg ${fv.registration_number}`);
  }
  if (typeof fv.documentation_number === "string" && fv.documentation_number) {
    parts.push(`USCG ${fv.documentation_number}`);
  }
  if (typeof fv.town_permit_number === "string" && fv.town_permit_number) {
    parts.push(`Town permit ${fv.town_permit_number}`);
  }
  return parts.length ? parts.join(" · ") : null;
}

const TARGET_LINK_CLASS =
  "inline-flex min-h-11 items-center rounded-xs font-medium text-tideline-abyss underline decoration-tideline-line underline-offset-3 transition-colors hover:text-tideline-magenta-hover hover:decoration-tideline-magenta-hover focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta sm:min-h-0 motion-reduce:transition-none";

function TenderSummaryRow({
  link,
  direction,
  mode,
  accessibleVesselIds,
  inaccessibleVesselIds,
  onEndLink,
  endingLinkId,
}: {
  link: VesselTenderLink;
  direction: "tender" | "parent";
  mode: VesselMode;
  accessibleVesselIds?: ReadonlySet<string>;
  inaccessibleVesselIds?: ReadonlySet<string>;
  onEndLink?: (link: VesselTenderLink) => void;
  endingLinkId?: string | null;
}) {
  const targetId =
    direction === "tender" ? link.tenderVesselId : link.parentVesselId;
  const targetName =
    direction === "tender" ? link.tenderVesselName : link.parentVesselName;
  const targetTypeName =
    direction === "tender"
      ? link.tenderVesselTypeName
      : link.parentVesselTypeName;
  const targetLengthFt =
    direction === "tender"
      ? link.tenderVesselLengthFt
      : link.parentVesselLengthFt;
  const targetRemovedAt =
    direction === "tender"
      ? link.tenderVesselRemovedAt
      : link.parentVesselRemovedAt;
  const linkable = canLinkTenderTarget({
    mode,
    active: link.active,
    targetId,
    targetRemovedAt,
    accessibleVesselIds,
    inaccessibleVesselIds,
  });

  return (
    <li className="flex flex-wrap items-start justify-between gap-2 rounded-lg border border-tideline-line bg-tideline-deep p-2.5 text-xs">
      <div className="min-w-0 flex-1 space-y-1">
        <div className="flex flex-wrap items-center gap-2">
          {linkable ? (
            <Link
              to={vesselPagePath("admin", targetId)}
              className={TARGET_LINK_CLASS}
            >
              {targetName || targetTypeName}
            </Link>
          ) : (
            <span className="font-medium text-tideline-abyss">
              {targetName || targetTypeName}
            </span>
          )}
          <span className="tideline-tabular text-tideline-slate">
            {targetTypeName} · {targetLengthFt} ft
          </span>
          <StateGlyph
            state={link.active ? "held" : "open"}
            label={link.active ? "Active" : "Ended"}
            size="sm"
          />
          {targetRemovedAt && (
            <StateGlyph state="in_grace" label="Removed" size="sm" />
          )}
        </div>
        <div className="flex flex-wrap items-center gap-x-2 gap-y-0.5 text-tideline-muted">
          <span className="tideline-tabular">
            {formatTenderDates(link.startAt, link.endAt)}
          </span>
          <span aria-hidden="true">·</span>
          <span>{tenderSourceLabel(link.sourceKind)}</span>
          {link.sourceRef && (
            <>
              <span aria-hidden="true">·</span>
              <span className="tideline-mono">{link.sourceRef}</span>
            </>
          )}
        </div>
      </div>
      {mode === "admin" && link.active && onEndLink && (
        <button
          type="button"
          onClick={() => onEndLink(link)}
          disabled={endingLinkId === link.id}
          className="inline-flex min-h-11 shrink-0 items-center justify-center rounded-lg border border-tideline-line bg-tideline-paper px-3 py-1.5 text-xs font-medium text-tideline-abyss transition-colors hover:bg-tideline-fog focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta disabled:opacity-50 sm:min-h-8 motion-reduce:transition-none"
        >
          {endingLinkId === link.id ? "Ending…" : "End link"}
        </button>
      )}
    </li>
  );
}

// VesselCard is one vessel as a card that opens to its full detail and its insurance.
// `insurance` undefined = not known yet (still loading); null = no policy linked.
// `mode` picks the area its links open in (convention #20): the vessel page of the viewer.
export function VesselCard({
  v,
  insurance,
  mode,
  defaultOpen = false,
  onHeroChanged,
  tenderLinks,
  accessibleVesselIds,
  inaccessibleVesselIds,
  onEndLink,
  endingLinkId,
}: {
  v: VesselLike;
  insurance: InsuranceLike | null | undefined;
  mode: VesselMode;
  defaultOpen?: boolean;
  /** Personal area only: the owner may set the profile photo from the card. */
  onHeroChanged?: (heroPhotoId: string) => void;
  /** Admin area only: tender links where this vessel is parent or tender. */
  tenderLinks?: VesselTenderLinks;
  /** Optional set of accessible vessel IDs in this town. */
  accessibleVesselIds?: ReadonlySet<string>;
  /** Optional set of denied/inaccessible vessel IDs. */
  inaccessibleVesselIds?: ReadonlySet<string>;
  /** Admin area only: trigger ending an active tender link. */
  onEndLink?: (link: VesselTenderLink) => void;
  endingLinkId?: string | null;
}) {
  const [open, setOpen] = useState(defaultOpen);
  const ref = vesselRef(v);
  const entries = Object.entries(v.fieldValues ?? {});
  const roleNames = distinctVerifiedRoleNames(v.roles);
  const activeParents =
    mode === "admin"
      ? (tenderLinks?.parentVessels ?? []).filter((link) => link.active)
      : [];
  const allTenders = mode === "admin" ? (tenderLinks?.tenders ?? []) : [];
  const allParents = mode === "admin" ? (tenderLinks?.parentVessels ?? []) : [];
  const hasTenderLinks = allTenders.length > 0 || allParents.length > 0;

  return (
    <Card className="p-4">
      <div className="flex items-center gap-3">
        {mode === "personal" && onHeroChanged ? (
          <ProfilePhotoPicker vessel={v} size="md" onChanged={onHeroChanged} />
        ) : (
          <VesselAvatar vessel={v} mode={mode} size="md" />
        )}
        <button
          type="button"
          aria-expanded={open}
          onClick={() => setOpen((o) => !o)}
          className="flex min-h-11 min-w-0 flex-1 items-center justify-between gap-3 rounded-lg text-left focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta"
        >
          <div className="min-w-0 flex-1">
            <div className="flex flex-wrap items-center gap-2">
              <span className="truncate font-medium text-tideline-abyss">
                {v.name}
              </span>
              {roleNames.map((role) => (
                <span
                  key={role}
                  className="inline-flex items-center rounded-full border border-tideline-line bg-tideline-fog px-2.5 py-0.5 text-xs font-medium text-tideline-abyss"
                >
                  {role}
                </span>
              ))}
              {activeParents.map((link) => (
                <span
                  key={link.id}
                  className="inline-flex items-center rounded-full border border-tideline-line bg-tideline-deep px-2 py-0.5"
                >
                  <StateGlyph
                    state="held"
                    label={`Tender to ${link.parentVesselName}`}
                    size="sm"
                  />
                </span>
              ))}
              {v.commercial && (
                <span className="inline-flex items-center rounded-full border border-tideline-line bg-tideline-fog px-2 py-0.5">
                  <StateGlyph state="open" label="commercial" size="sm" />
                </span>
              )}
              {v.removedAt && (
                <span className="inline-flex items-center rounded-full border border-tideline-line bg-tideline-fog px-2 py-0.5">
                  <StateGlyph state="in_grace" label="Removed" size="sm" />
                </span>
              )}
            </div>
            {ref && (
              <div className="mt-1 tideline-mono text-xs text-tideline-muted">
                {ref}
              </div>
            )}
            {insurance === null ? (
              <div className="mt-1">
                <StateGlyph state="open" label="No insurance" size="sm" />
              </div>
            ) : (
              insurance && (
                <div className="mt-1 text-xs text-tideline-slate">
                  Insurance: {insurance.insuredName}
                </div>
              )
            )}
          </div>
          <div className="shrink-0 text-right text-sm">
            <div className="text-tideline-abyss">{v.typeName}</div>
            <div className="tideline-tabular text-tideline-muted">
              {v.lengthFt} ft
            </div>
            <div className="mt-1 text-xs text-tideline-muted">
              {open ? "Hide details ▲" : "View details ▼"}
            </div>
          </div>
        </button>
      </div>

      {open && (
        <div className="mt-3 space-y-3 border-t border-tideline-line pt-3 text-sm">
          <div className="flex items-center justify-between gap-3">
            <Link
              to={vesselPagePath(mode, v.id)}
              className="inline-flex min-h-11 items-center rounded-xs text-sm font-medium text-tideline-abyss underline decoration-tideline-line underline-offset-3 hover:text-tideline-magenta-hover hover:decoration-tideline-magenta-hover focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta sm:min-h-0"
            >
              Open →
            </Link>
            {v.removedAt && (
              <span className="tideline-tabular text-xs text-tideline-slate">
                Removed by the owner on {formatDay(v.removedAt)}
              </span>
            )}
          </div>
          <dl className="space-y-1.5 [&_dd]:font-medium [&_dd]:text-tideline-abyss [&_dt]:text-tideline-muted">
            <DetailRow label="Type" value={v.typeName} />
            <DetailRow
              label="Length"
              value={<span className="tideline-tabular">{v.lengthFt} ft</span>}
            />
            <DetailRow label="Commercial" value={v.commercial ? "Yes" : "No"} />
            {entries.map(([k, val]) => (
              <DetailRow
                key={k}
                label={humanizeKey(k)}
                value={
                  MONO_FIELD_KEYS.has(k) ? (
                    <span className="tideline-mono">{formatValue(val)}</span>
                  ) : (
                    formatValue(val)
                  )
                }
              />
            ))}
          </dl>

          {mode === "admin" && hasTenderLinks && (
            <div className="space-y-2.5 border-t border-tideline-line pt-3">
              {allTenders.length > 0 && (
                <div className="space-y-1.5">
                  <div className="text-xs font-semibold uppercase tracking-wide text-tideline-muted">
                    Tenders
                  </div>
                  <ul className="space-y-2" aria-label={`Tenders for ${v.name}`}>
                    {allTenders.map((link) => (
                      <TenderSummaryRow
                        key={link.id}
                        link={link}
                        direction="tender"
                        mode={mode}
                        accessibleVesselIds={accessibleVesselIds}
                        inaccessibleVesselIds={inaccessibleVesselIds}
                        onEndLink={onEndLink}
                        endingLinkId={endingLinkId}
                      />
                    ))}
                  </ul>
                </div>
              )}
              {allParents.length > 0 && (
                <div className="space-y-1.5">
                  <div className="text-xs font-semibold uppercase tracking-wide text-tideline-muted">
                    Parent vessels
                  </div>
                  <ul
                    className="space-y-2"
                    aria-label={`Parent vessels for ${v.name}`}
                  >
                    {allParents.map((link) => (
                      <TenderSummaryRow
                        key={link.id}
                        link={link}
                        direction="parent"
                        mode={mode}
                        accessibleVesselIds={accessibleVesselIds}
                        inaccessibleVesselIds={inaccessibleVesselIds}
                        onEndLink={onEndLink}
                        endingLinkId={endingLinkId}
                      />
                    ))}
                  </ul>
                </div>
              )}
            </div>
          )}

          <div>
            <div className="text-xs font-semibold uppercase tracking-wide text-tideline-muted">
              Insurance
            </div>
            {insurance ? (
              <div className="mt-1.5">
                <InsuranceSummary ins={insurance} mode={mode} />
              </div>
            ) : (
              <div className="mt-1 text-sm text-tideline-muted">
                No insurance policy linked.
              </div>
            )}
          </div>
        </div>
      )}
    </Card>
  );
}
