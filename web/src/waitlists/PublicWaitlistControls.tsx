import { useEffect, useRef, useState } from "react";
import { Link } from "react-router";
import type { components } from "@harbor/core";
import { api } from "../auth/csrf";
import { serverMessage } from "../lib/apiCall";
import { useAutosave } from "../lib/useAutosave";
import { SaveStatus } from "../ui/SaveStatus";

export type WaitlistRedactedField =
  components["schemas"]["WaitlistDirectoryItem"]["redactedFields"][number];

const REDACT_CONTROLS: {
  field: WaitlistRedactedField;
  label: string;
  aliases?: WaitlistRedactedField[];
}[] = [
  { field: "applicantName", label: "Name", aliases: ["firstName", "lastName"] },
  { field: "vesselName", label: "Vessel" },
  { field: "vesselLengthFt", label: "Length" },
  { field: "waitingSince", label: "Waiting date", aliases: ["waitlistedAt"] },
];

/**
 * Autosaved municipality setting card controlling public /waitlists publication.
 * Contains zero nested <form> elements.
 */
export function PublicWaitlistSettingsCard({
  brand,
  enabled,
  onChange,
}: {
  brand: string;
  enabled: boolean;
  onChange: (enabled: boolean) => void;
}) {
  const [draft, setDraft] = useState(enabled);
  const draftRef = useRef(enabled);

  useEffect(() => {
    setDraft(enabled);
    draftRef.current = enabled;
  }, [enabled]);

  const autosave = useAutosave({
    save: async () => {
      const { data, error, response } = await api.PUT("/admin/waitlist/settings", {
        body: { enabled: draftRef.current },
      });
      if (!response.ok || error) {
        return { ok: false, error: serverMessage(error) || "Could not save waitlist setting." };
      }
      onChange(Boolean(data?.enabled ?? draftRef.current));
      return { ok: true };
    },
  });

  return (
    <div className="rounded-xl border border-tideline-line bg-tideline-paper p-4">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h2 className="text-sm font-semibold text-tideline-abyss">Public waitlist page</h2>
          <p className="mt-0.5 text-xs text-tideline-slate">
            Show queue position, applicant name, vessel name, vessel length, and waiting date at /waitlists.
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-3">
          <label className="inline-flex min-h-11 items-center gap-2 text-sm font-medium text-tideline-abyss sm:min-h-9">
            <input
              type="checkbox"
              checked={draft}
              onChange={(e) => {
                const next = e.target.checked;
                setDraft(next);
                draftRef.current = next;
                void autosave.saveNow();
              }}
              className="h-4 w-4 rounded border-tideline-line"
              style={{ accentColor: brand }}
            />
            Publish waitlists at /waitlists
          </label>
          <SaveStatus status={autosave.status} error={autosave.error} onRetry={() => void autosave.retry()} />
          {draft && (
            <Link
              to="/waitlists"
              className="inline-flex min-h-11 items-center text-sm underline underline-offset-3 sm:min-h-9"
              style={{ color: brand }}
            >
              Open /waitlists
            </Link>
          )}
        </div>
      </div>
    </div>
  );
}

/**
 * Inline row controls for suppressing or redacting fields on the public /waitlists page.
 * Stops click propagation so row checkboxes do not navigate away from the directory.
 */
export function PublicWaitlistEntryControls({
  entryId,
  label,
  suppressed: initialSuppressed,
  redactedFields: initialRedactedFields,
  brand,
  onEntryChange,
}: {
  entryId: string;
  label: string;
  suppressed: boolean;
  redactedFields: readonly WaitlistRedactedField[];
  brand: string;
  onEntryChange: (
    applicationId: string,
    next: { suppressed: boolean; redactedFields: WaitlistRedactedField[] },
  ) => void;
}) {
  const [suppressed, setSuppressed] = useState(Boolean(initialSuppressed));
  const [redacted, setRedacted] = useState<WaitlistRedactedField[]>([...initialRedactedFields]);
  const suppressedRef = useRef(suppressed);
  const redactedRef = useRef(redacted);

  useEffect(() => {
    const nextSup = Boolean(initialSuppressed);
    const nextRed = [...initialRedactedFields];
    setSuppressed(nextSup);
    setRedacted(nextRed);
    suppressedRef.current = nextSup;
    redactedRef.current = nextRed;
  }, [initialSuppressed, initialRedactedFields]);

  const autosave = useAutosave({
    save: async () => {
      const sent = {
        suppressed: suppressedRef.current,
        redactedFields: [...redactedRef.current],
      };
      const { error, response } = await api.PUT("/admin/applications/{id}/public-waitlist", {
        params: { path: { id: entryId } },
        body: sent,
      });
      if (!response.ok || error) {
        return { ok: false, error: serverMessage(error) || "Could not update waitlist entry." };
      }
      onEntryChange(entryId, sent);
      return { ok: true };
    },
  });

  function toggleSuppressed(next: boolean) {
    setSuppressed(next);
    suppressedRef.current = next;
    void autosave.saveNow();
  }

  function isFieldRedacted(field: WaitlistRedactedField, aliases?: WaitlistRedactedField[]): boolean {
    if (redacted.includes(field)) return true;
    return aliases ? aliases.every((a) => redacted.includes(a)) : false;
  }

  function toggleField(field: WaitlistRedactedField, aliases?: WaitlistRedactedField[]) {
    const currentlyRedacted = isFieldRedacted(field, aliases);
    const removeSet = new Set<WaitlistRedactedField>([field, ...(aliases ?? [])]);
    const next = currentlyRedacted
      ? redactedRef.current.filter((f) => !removeSet.has(f))
      : Array.from(new Set([...redactedRef.current, field]));
    setRedacted(next);
    redactedRef.current = next;
    void autosave.saveNow();
  }

  return (
    <div
      onClick={(e) => e.stopPropagation()}
      onKeyDown={(e) => e.stopPropagation()}
      className="flex flex-wrap items-center gap-x-3 gap-y-1.5 text-xs text-tideline-slate"
    >
      <label className="inline-flex min-h-9 items-center gap-1.5 font-medium text-tideline-abyss">
        <input
          type="checkbox"
          checked={suppressed}
          aria-label={`Suppress row for ${label}`}
          onChange={(ev) => toggleSuppressed(ev.target.checked)}
          className="h-4 w-4 rounded border-tideline-line"
          style={{ accentColor: brand }}
        />
        Suppress row
      </label>
      <span className="text-tideline-muted">Redact:</span>
      {REDACT_CONTROLS.map((ctrl) => (
        <label key={ctrl.field} className="inline-flex min-h-9 items-center gap-1">
          <input
            type="checkbox"
            checked={isFieldRedacted(ctrl.field, ctrl.aliases)}
            aria-label={`Redact ${ctrl.label.toLowerCase()} for ${label}`}
            onChange={() => toggleField(ctrl.field, ctrl.aliases)}
            className="h-4 w-4 rounded border-tideline-line"
            style={{ accentColor: brand }}
          />
          {ctrl.label}
        </label>
      ))}
      <SaveStatus status={autosave.status} error={autosave.error} onRetry={() => void autosave.retry()} />
    </div>
  );
}
