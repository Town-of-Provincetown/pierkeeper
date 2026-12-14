import { useMemo } from "react";
import { Link } from "react-router";
import type { components } from "@harbor/core";
import { requiredAtSubmit } from "../lib/fieldRequirement";
import { isEmptyProfileValue } from "../lib/profile";
import { ProfileForm } from "../people/ProfileForm";
import { ProfileSummary } from "../people/ProfileSummary";
import { DetailsCard } from "../tideline/DetailsLayout";
import { StateGlyph } from "../tideline/StateGlyph";
import { fmtDate } from "./format";

type Applicant = components["schemas"]["ApplicantSummary"];
type ProfileField = components["schemas"]["ProfileField"];

const LINK_CLASS =
  "inline-flex min-h-11 items-center rounded-xs text-xs font-medium text-tideline-abyss underline decoration-tideline-line underline-offset-3 transition-colors hover:text-tideline-magenta-hover hover:decoration-tideline-magenta-hover focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta sm:min-h-0 motion-reduce:transition-none";

// ApplicantCard is the admin's view of who applied: the account, and the applicant's profile
// against the municipality's schema, with what is still missing. The harbormaster can fill the
// profile in with the shared ProfileForm. Admin view only.
export function ApplicantCard({
  applicant,
  profileFields,
  editing,
  onEdit,
  onCancel,
  onSaved,
}: {
  applicant: Applicant;
  profileFields: ProfileField[];
  editing: boolean;
  onEdit: () => void;
  onCancel: () => void;
  onSaved: () => void;
  brand?: string;
}) {
  const a = applicant;
  const values = (a.profileValues ?? {}) as Record<string, unknown>;
  const complete = a.profileComplete;
  const missing = useMemo(
    () => profileFields.filter((f) => requiredAtSubmit(f.requirement) && isEmptyProfileValue(f.type, values[f.key])),
    [profileFields, values],
  );
  const activeAccount = a.accountStatus === "active";

  return (
    <DetailsCard
      title="Applicant"
      headingId="applicant-heading"
      action={
        <Link to={`/console/users/${a.userId}`} className={LINK_CLASS}>
          View user →
        </Link>
      }
      className="space-y-3.5"
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="text-sm font-semibold text-tideline-abyss wrap-anywhere">{a.displayName || a.email}</div>
        <span
          className={`inline-flex items-center rounded-full border px-2 py-0.5 ${
            activeAccount
              ? "border-tideline-line bg-tideline-paper"
              : "border-tideline-line bg-tideline-fog"
          }`}
        >
          <StateGlyph
            state={activeAccount ? "held" : "open"}
            label={activeAccount ? "Account active" : a.accountStatus}
            size="sm"
          />
        </span>
      </div>

      <dl className="grid grid-cols-1 gap-x-4 gap-y-2.5 text-sm sm:grid-cols-2">
        <div className="min-w-0 sm:col-span-2">
          <dt className="text-xs font-medium text-tideline-muted">Email</dt>
          <dd className="mt-0.5 font-medium text-tideline-abyss wrap-anywhere">
            <span>{a.email}</span>
            <span className="ml-1.5 text-xs font-normal text-tideline-muted">
              · {a.emailVerified ? "verified" : "unverified"}
            </span>
          </dd>
        </div>
        {a.phone && (
          <div className="min-w-0">
            <dt className="text-xs font-medium text-tideline-muted">Phone</dt>
            <dd className="mt-0.5 tideline-tabular font-medium text-tideline-abyss">{a.phone}</dd>
          </div>
        )}
        <div className="min-w-0">
          <dt className="text-xs font-medium text-tideline-muted">Customer since</dt>
          <dd className="mt-0.5 tideline-tabular font-medium text-tideline-abyss">{fmtDate(a.createdAt)}</dd>
        </div>
      </dl>

      {profileFields.length > 0 && (
        <div
          className={`rounded-xl border p-3 ${
            complete
              ? "border-tideline-line bg-tideline-deep"
              : "border-[#EBC3DA] bg-[#FBF0F6]"
          }`}
        >
          <div className="flex flex-wrap items-center justify-between gap-2">
            {complete ? (
              <StateGlyph state="held" label="Profile complete ✓" size="sm" />
            ) : (
              <span className="text-xs font-medium text-tideline-magenta-hover">
                Profile incomplete — missing: {missing.map((f) => f.label).join(", ") || "—"}
              </span>
            )}
            {!editing && (
              <button
                type="button"
                onClick={onEdit}
                className="inline-flex min-h-11 items-center justify-center rounded-lg border border-tideline-line bg-tideline-paper px-3 py-1 text-xs font-medium text-tideline-abyss transition-colors hover:bg-tideline-fog focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta sm:min-h-8 motion-reduce:transition-none"
              >
                {complete ? "Edit profile" : "Fill in"}
              </button>
            )}
          </div>
          <div className="mt-2.5">
            {editing ? (
              <ProfileForm
                fields={profileFields}
                initial={values}
                userId={a.userId}
                idPrefix="hm-profile"
                onDone={onCancel}
                onSaved={onSaved}
              />
            ) : (
              <ProfileSummary fields={profileFields} values={values} />
            )}
          </div>
        </div>
      )}
    </DetailsCard>
  );
}
