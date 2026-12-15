import { useMemo, useState } from "react";
import { Link } from "react-router";
import type { components } from "@harbor/core";
import { apiPath } from "../lib/appBase";
import { api } from "../auth/csrf";
import { useFlash } from "../flash/FlashProvider";
import { apiCall } from "../lib/apiCall";
import { formatPeriod } from "../lib/format";
import { waitlistRank } from "../lib/queueLane";
import { isWaitlistStatus } from "../waitlists/WaitlistEntryAdapter";
import { fmtDate } from "./format";
import { DynamicField, type DynField, type FieldKind } from "../ui/DynamicField";
import type { DocumentConfig } from "../ui/DocumentField";
import { FormShell } from "../ui/FormShell";
import { InsuranceSummary } from "../people/InsuranceSummary";
import { DetailsCard } from "../tideline/DetailsLayout";
import { FieldsBox, type FieldsBoxField, type FieldsBoxFieldKind } from "../tideline/FieldsBox";
import { StateGlyph } from "../tideline/StateGlyph";

type PermitView = components["schemas"]["PermitView"];
type Detail = components["schemas"]["AdminApplicationDetail"];
type OutstandingItem = components["schemas"]["OutstandingItem"];

// A custom field's label and type, from the permit-type catalog (field ids are global UUIDs).
export type FieldDef = { label: string; type: string };

export type PermitTypeFieldDef = {
  id?: string;
  label: string;
  type: string;
  options?: string[];
  config?: Record<string, unknown>;
  hmAssigned?: boolean;
};

function inferFieldKind(value: unknown): FieldsBoxFieldKind {
  if (typeof value === "boolean") return "boolean";
  if (typeof value === "number") return "number";
  return "text";
}

function normalizeFieldKind(rawType: string | undefined, value: unknown): FieldsBoxFieldKind {
  switch (rawType) {
    case "text":
    case "textarea":
    case "number":
    case "date":
    case "select":
    case "boolean":
    case "address":
    case "document":
      return rawType;
    default:
      return inferFieldKind(value);
  }
}

function isRawEmpty(value: unknown): boolean {
  if (value === null || value === undefined) return true;
  if (typeof value === "string") return value.trim() === "";
  if (Array.isArray(value)) return value.length === 0;
  return false;
}

const LINK_CLASS =
  "inline-flex min-h-11 items-center rounded-xs text-xs font-medium text-tideline-abyss underline decoration-tideline-line underline-offset-3 transition-colors hover:text-tideline-magenta-hover hover:decoration-tideline-magenta-hover focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta sm:min-h-0 motion-reduce:transition-none";

const DYNAMIC_TIDELINE_CLASS =
  "space-y-3 [&_label>span]:text-xs [&_label>span]:font-medium [&_label>span]:text-tideline-slate [&_input:not([type=checkbox]):not([type=file])]:min-h-11 [&_input:not([type=checkbox]):not([type=file])]:bg-tideline-paper [&_input:not([type=checkbox]):not([type=file])]:text-sm [&_input:not([type=checkbox]):not([type=file])]:text-tideline-abyss sm:[&_input:not([type=checkbox]):not([type=file])]:min-h-10 [&_textarea]:min-h-20 [&_textarea]:bg-tideline-paper [&_textarea]:text-sm [&_textarea]:text-tideline-abyss [&_select]:min-h-11 [&_select]:bg-tideline-paper [&_select]:text-sm [&_select]:text-tideline-abyss sm:[&_select]:min-h-10 [&_input[type=file]]:min-h-11 [&_input[type=file]]:py-2 sm:[&_input[type=file]]:min-h-10 [&_input]:focus-visible:outline-2 [&_input]:focus-visible:outline-offset-2 [&_input]:focus-visible:outline-tideline-magenta [&_textarea]:focus-visible:outline-2 [&_textarea]:focus-visible:outline-offset-2 [&_textarea]:focus-visible:outline-tideline-magenta [&_select]:focus-visible:outline-2 [&_select]:focus-visible:outline-offset-2 [&_select]:focus-visible:outline-tideline-magenta";

// RecordDetails renders the permit or application facts and custom-field answers using Tideline
// FieldsBox (preserving configured custom fields, false -> "No", 0 -> "0", absent -> "Unknown").
export function RecordDetails({
  view,
  detail,
  fieldDefs,
  permitTypeFields = [],
  asAdmin,
}: {
  view: PermitView;
  detail?: Detail | null;
  fieldDefs: Map<string, FieldDef>;
  permitTypeFields?: readonly PermitTypeFieldDef[];
  asAdmin: boolean;
}) {
  const granted = view.phase === "granted";
  const isWaitlistPhase = !granted && isWaitlistStatus(view.status);
  const waitlist = view.phase === "application" ? waitlistRank(view.waitlistPosition, view.waitlistSize) : null;
  const vesselSub = [view.vesselType, view.vesselLoaFt != null ? `${view.vesselLoaFt} ft` : undefined]
    .filter(Boolean)
    .join(" · ");

  const { fields, values } = useMemo(() => {
    const rawValues = { ...(detail?.fieldValues ?? {}), ...(view.fieldValues ?? {}) } as Record<string, unknown>;
    const list: FieldsBoxField[] = [
      {
        key: "__permit_type__",
        label: "Permit type",
        type: "text",
      },
    ];
    const mappedValues: Record<string, unknown> = {
      __permit_type__: view.permitTypeName,
    };

    if (detail?.kind) {
      list.push({ key: "__kind__", label: "Kind", type: "text" });
      mappedValues.__kind__ = detail.kind;
    }

    list.push({
      key: "__period__",
      label: "Period",
      type: "text",
      tabular: true,
    });
    mappedValues.__period__ = formatPeriod(view.periodStart, view.periodEnd);

    if (waitlist) {
      list.push({
        key: "__waitlist__",
        label: "Waitlist position",
        type: "text",
        tabular: true,
      });
      mappedValues.__waitlist__ = waitlist;
    }

    if (isWaitlistPhase) {
      list.push({
        key: "__waiting_since__",
        label: "Waiting since",
        type: "text",
        tabular: true,
      });
      mappedValues.__waiting_since__ = view.waitlistedAt ? fmtDate(view.waitlistedAt) : "Unknown";

      list.push({
        key: "__declined_offers__",
        label: "Declined offers",
        type: "text",
        tabular: true,
      });
      mappedValues.__declined_offers__ = String(view.rejectedOffers ?? 0);

      list.push({
        key: "__rate_class__",
        label: "Rate class",
        type: "text",
        formatValue: () => <span className="text-tideline-muted">— · Schema pending</span>,
      });
      mappedValues.__rate_class__ = "— · Schema pending";

      list.push({
        key: "__this_season__",
        label: "This season",
        type: "text",
        formatValue: () => <span className="text-tideline-muted">— · Schema pending</span>,
      });
      mappedValues.__this_season__ = "— · Schema pending";
    }

    if (view.holderName || view.holderEmail) {
      list.push({
        key: "__owner__",
        label: "Owner",
        type: "text",
        formatValue: () => (
          <span>
            <span className="block">{view.holderName || view.holderEmail}</span>
            {view.holderName && view.holderEmail && (
              <span className="block text-xs font-normal text-tideline-slate break-all">
                {view.holderEmail}
              </span>
            )}
          </span>
        ),
      });
      mappedValues.__owner__ = view.holderName || view.holderEmail;
    }

    if (view.vesselName || vesselSub) {
      list.push({
        key: "__vessel__",
        label: "Vessel",
        type: "text",
        formatValue: () => (
          <span>
            <span className="block">{view.vesselName || vesselSub}</span>
            {view.vesselName && vesselSub && (
              <span className="block tideline-tabular text-xs font-normal text-tideline-slate">
                {vesselSub}
              </span>
            )}
          </span>
        ),
      });
      mappedValues.__vessel__ = view.vesselName || vesselSub;
    }

    if (view.appliedAt) {
      const applied = new Date(view.appliedAt);
      if (!Number.isNaN(applied.getTime())) {
        list.push({
          key: "__applied__",
          label: "Applied",
          type: "text",
          tabular: true,
        });
        mappedValues.__applied__ = applied.toLocaleDateString("en-US", {
          month: "short",
          day: "numeric",
          year: "numeric",
        });
      }
    }

    if (granted && view.approvedByName) {
      list.push({
        key: "__approved_by__",
        label: "Approved by",
        type: "text",
      });
      mappedValues.__approved_by__ = view.approvedByName;
    }

    if (view.location && view.location.kind !== "none" && view.location.label) {
      list.push({
        key: "__location__",
        label: view.location.kind === "mooring" ? "Mooring" : "Spot",
        type: "text",
        mono: true,
      });
      mappedValues.__location__ = view.location.label;
    }

    const seen = new Set<string>();
    for (const f of permitTypeFields) {
      if (!f.id) continue;
      if (f.hmAssigned && !granted && isRawEmpty(rawValues[f.id])) {
        continue;
      }
      seen.add(f.id);
      const fieldType = normalizeFieldKind(f.type, rawValues[f.id]);
      list.push({
        key: f.id,
        label: f.label,
        type: fieldType,
        options: f.options,
        config: f.config as DocumentConfig | undefined,
      });
      if (f.id in rawValues) {
        mappedValues[f.id] = rawValues[f.id];
      }
    }

    for (const [k, v] of Object.entries(rawValues)) {
      if (seen.has(k) || isRawEmpty(v)) continue;
      seen.add(k);
      const def = fieldDefs.get(k);
      list.push({
        key: k,
        label: def?.label ?? k,
        type: normalizeFieldKind(def?.type, v),
      });
      mappedValues[k] = v;
    }

    if (detail?.note) {
      list.push({
        key: "__applicant_note__",
        label: "Note from the applicant",
        type: "textarea",
        fullWidth: true,
        formatValue: (val) => (
          <span className="font-normal text-tideline-slate">{`“${String(val)}”`}</span>
        ),
      });
      mappedValues.__applicant_note__ = detail.note;
    }

    return { fields: list, values: mappedValues };
  }, [detail, fieldDefs, granted, isWaitlistPhase, permitTypeFields, vesselSub, view, waitlist]);

  return (
    <FieldsBox
      title={isWaitlistPhase ? "Entry details" : "Permit details"}
      headingId="permit-details-heading"
      fields={fields}
      values={values}
      canEdit={false}
      readOnly
      recordKey={view.permitId || view.applicationId || view.reference || view.permitNumber || "record"}
      documentHref={(docId) => apiPath(asAdmin ? `/admin/documents/${docId}` : `/documents/${docId}`)}
    />
  );
}

// RecordConditions displays non-empty standard and special conditions on a permit record.
// Empty blocks stay hidden.
export function RecordConditions({ view }: { view: PermitView }) {
  const std = view.standardConditions?.trim();
  const spc = view.specialConditions?.trim();
  if (!std && !spc) return null;
  return (
    <DetailsCard title="Conditions" headingId="conditions-heading" className="divide-y divide-tideline-line p-0">
      {std && (
        <div className="p-4">
          <h3 className="text-xs font-medium text-tideline-muted">Standard conditions</h3>
          <p className="mt-1 whitespace-pre-wrap text-sm text-tideline-abyss wrap-anywhere">{std}</p>
        </div>
      )}
      {spc && (
        <div className="p-4">
          <h3 className="text-xs font-medium text-tideline-muted">Special conditions</h3>
          <p className="mt-1 whitespace-pre-wrap text-sm text-tideline-abyss wrap-anywhere">{spc}</p>
        </div>
      )}
    </DetailsCard>
  );
}

// InsuranceSection is the insurance policy linked to the record's vessel.
export function InsuranceSection({
  view,
  asAdmin = false,
  viewerIsHolder = false,
}: {
  view: PermitView;
  asAdmin?: boolean;
  viewerIsHolder?: boolean;
}) {
  if (!view.insurance) return null;
  return (
    <DetailsCard
      title="Insurance"
      headingId="insurance-heading"
      action={
        !asAdmin && viewerIsHolder ? (
          <Link to="/account/vessels" className={LINK_CLASS}>
            Manage →
          </Link>
        ) : undefined
      }
    >
      <InsuranceSummary ins={view.insurance} mode={asAdmin ? "admin" : "personal"} />
    </DetailsCard>
  );
}

// OutstandingRequirements lists what the applicant must still provide before approval. The
// applicant fixes each item here (PUT /me/profile); the admin reads the list.
export function OutstandingRequirements({
  items,
  editable,
  onSaved,
}: {
  items: OutstandingItem[];
  editable: boolean;
  brand?: string;
  onSaved: () => void;
}) {
  const flash = useFlash();
  const [values, setValues] = useState<Record<string, unknown>>({});
  const [saving, setSaving] = useState(false);

  async function save() {
    setSaving(true);
    await apiCall(() => api.PUT("/me/profile", { body: { values } }), {
      flash,
      success: "Saved — thanks. We'll review your application.",
      errors: { 400: "Please complete the highlighted fields." },
      onSuccess: onSaved,
    });
    setSaving(false);
  }

  return (
    <DetailsCard
      title="Outstanding requirements"
      headingId="outstanding-heading"
      className="border-tideline-line border-l-[3px] border-l-tideline-magenta"
      action={
        <span className="inline-flex items-center rounded-full border border-tideline-magenta/30 bg-tideline-magenta/10 px-2 py-0.5">
          <StateGlyph
            state="asked_for"
            label={editable ? "Action needed" : `${items.length} pending`}
            size="sm"
          />
        </span>
      }
    >
      <p className="mb-3 text-sm text-tideline-slate">
        {editable
          ? "A few items are needed before your permit can be approved."
          : "The applicant still needs to provide:"}
      </p>
      {editable ? (
        <FormShell
          onSubmit={(e) => {
            e?.preventDefault();
            void save();
          }}
          className={DYNAMIC_TIDELINE_CLASS}
        >
          {items.map((it) => (
            <DynamicField
              key={it.fieldKey}
              field={
                {
                  key: it.fieldKey,
                  label: it.label,
                  type: it.type as FieldKind,
                  required: true,
                  config: it.config as DynField["config"],
                } as DynField
              }
              value={values[it.fieldKey]}
              onChange={(v) => setValues((s) => ({ ...s, [it.fieldKey]: v }))}
              idPrefix="outstanding"
            />
          ))}
          <button
            type="submit"
            disabled={saving}
            className="inline-flex min-h-11 items-center justify-center rounded-lg bg-tideline-magenta px-4 py-2 text-xs font-semibold text-white transition-colors hover:bg-tideline-magenta-hover focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta disabled:opacity-50 sm:min-h-10 motion-reduce:transition-none"
          >
            {saving ? "Submitting…" : "Submit requirements"}
          </button>
        </FormShell>
      ) : (
        <ul className="list-disc space-y-1 pl-5 text-sm text-tideline-abyss">
          {items.map((it) => (
            <li key={it.fieldKey}>{it.label}</li>
          ))}
        </ul>
      )}
    </DetailsCard>
  );
}

// ReviewYourInfo (the applicant's own application) points to the pages that edit the details
// the harbormaster reviews: the boat and its insurance, and the contact details.
export function ReviewYourInfo({ view }: { view: PermitView; brand?: string }) {
  const vesselParts = [
    view.vesselName,
    view.vesselType,
    view.vesselLoaFt != null ? `${view.vesselLoaFt} ft` : undefined,
  ].filter(Boolean);

  return (
    <DetailsCard title="Review your information" headingId="review-info-heading" className="space-y-3">
      <p className="text-xs text-tideline-slate">
        Make sure everything's correct — the harbormaster reviews these with your application.
      </p>
      <ul className="divide-y divide-tideline-line text-sm">
        <li className="flex flex-wrap items-center justify-between gap-2 py-2.5">
          <span className="min-w-0">
            <span className="text-tideline-abyss">
              Boat: <span className="font-medium">{vesselParts.join(" · ") || "—"}</span>
            </span>
            <span className="block text-xs">
              Insurance:{" "}
              {view.insurance ? (
                <span className="text-tideline-slate">{view.insurance.provider || "on file"}</span>
              ) : (
                <span className="font-medium text-tideline-magenta-hover">none on file</span>
              )}
            </span>
          </span>
          <Link to="/account/vessels" className={`${LINK_CLASS} shrink-0 text-sm`}>
            Edit boat &amp; insurance →
          </Link>
        </li>
        <li className="flex flex-wrap items-center justify-between gap-2 py-2.5">
          <span className="text-tideline-abyss">Your contact details</span>
          <Link to="/account/profile" className={`${LINK_CLASS} shrink-0 text-sm`}>
            Update →
          </Link>
        </li>
      </ul>
      {!view.insurance && (
        <p className="rounded-lg border border-[#EBC3DA] bg-[#FBF0F6] px-3 py-2 text-xs text-tideline-magenta-hover">
          No insurance is on file for this boat. Open <span className="font-semibold">Edit boat &amp; insurance</span>{" "}
          to add a policy so the harbormaster can approve your permit.
        </p>
      )}
    </DetailsCard>
  );
}
