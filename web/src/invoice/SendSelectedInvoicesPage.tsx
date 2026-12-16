import { useCallback, useEffect, useId, useMemo, useRef, useState } from "react";
import { Link, useLocation, useNavigate } from "react-router";
import type { components } from "@harbor/core";
import { api } from "../auth/csrf";
import { Notice } from "../auth/ui";
import { useFlash } from "../flash/FlashProvider";
import { serverField, serverMessage } from "../lib/apiCall";
import {
  buildBulkRestoreNavigation,
  clearBulkSelectionHandoff,
  clearBulkSelectionRestore,
  readBulkSelectionHandoff,
  type BulkSelectionHandoff,
} from "../lib/bulkSelection";
import { FieldError, fieldBorder, useFormErrors } from "../lib/formErrors";
import { money } from "../lib/format";
import { createAbortableRequestManager, isAbortError, isSafeInternalPath } from "../lib/indexUrlState";
import { useContextSlug } from "../tenant/context";
import { useTenant } from "../tenant/TenantThemeProvider";
import { DetailsCard } from "../tideline/DetailsLayout";
import { StateGlyph } from "../tideline/StateGlyph";
import { FormShell } from "../ui/FormShell";
import { usePageTitle } from "../usePageTitle";

type SelectedInvoicesPreview = components["schemas"]["SelectedInvoicesPreview"];
type SelectedInvoicesRequest = components["schemas"]["SelectedInvoicesRequest"];
type SelectedInvoicesScope = components["schemas"]["SelectedInvoicesScope"];
type SendSelectedInvoicesResult = components["schemas"]["SendSelectedInvoicesResult"];

export interface PersonInvoiceSelectionMeta {
  label: string;
  email?: string | null;
}

export interface PermitInvoiceSelectionMeta {
  permitId: string | null;
  applicationId: string | null;
  label: string;
  holderName: string;
  permitTypeName: string;
}

type SelectedRecordMeta = PersonInvoiceSelectionMeta | PermitInvoiceSelectionMeta;

interface ResolvedSelectedRecord {
  rowId: string;
  label: string;
  subline: string;
  apiId: string | null;
  ungranted: boolean;
}

interface SendAttemptOptions {
  skipSentWithinDays: number;
  overrideResendWindow: boolean;
}

const DEFAULT_SKIP_SENT_DAYS = 7;
const MAX_NOTE_RUNES = 2000;
const UUID_RE = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

const PRIMARY_BUTTON_CLASS =
  "inline-flex min-h-11 items-center justify-center rounded-lg bg-tideline-magenta px-4 py-2 text-sm font-medium text-white transition-colors hover:bg-tideline-magenta-hover focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta disabled:cursor-not-allowed disabled:opacity-50 motion-reduce:transition-none";

const SECONDARY_BUTTON_CLASS =
  "inline-flex min-h-11 items-center justify-center rounded-lg border border-tideline-line bg-tideline-paper px-3.5 py-2 text-sm font-medium text-tideline-abyss transition-colors hover:bg-tideline-fog focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta disabled:cursor-not-allowed disabled:opacity-50 motion-reduce:transition-none";

const COMPACT_ACTION_CLASS =
  "inline-flex min-h-11 sm:min-h-8 items-center justify-center rounded-lg border border-tideline-line bg-tideline-paper px-2.5 py-1 text-xs font-medium text-tideline-abyss transition-colors hover:bg-tideline-fog focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta disabled:cursor-not-allowed disabled:opacity-50 motion-reduce:transition-none";

function parseSkipSentWithinDays(raw: string): number | null {
  const trimmed = raw.trim();
  if (!/^\d+$/.test(trimmed)) return null;
  const parsed = Number(trimmed);
  if (!Number.isSafeInteger(parsed) || parsed < 0) return null;
  return parsed;
}

function isPermitMeta(meta: SelectedRecordMeta | undefined): meta is PermitInvoiceSelectionMeta {
  return Boolean(meta && "permitId" in meta);
}

function resolveSelectedRecords(
  scope: SelectedInvoicesScope,
  rowIds: readonly string[],
  metaByRowId?: Record<string, SelectedRecordMeta>,
): {
  records: ResolvedSelectedRecord[];
  apiTargetIds: string[];
  excludedUngrantedRecords: ResolvedSelectedRecord[];
} {
  const records: ResolvedSelectedRecord[] = [];
  const apiTargetIds: string[] = [];
  const seenApiIds = new Set<string>();
  const excludedUngrantedRecords: ResolvedSelectedRecord[] = [];

  for (const rowId of rowIds) {
    const meta = metaByRowId?.[rowId];
    if (scope === "people") {
      const personMeta = meta && !isPermitMeta(meta) ? meta : undefined;
      records.push({
        rowId,
        label: personMeta?.label?.trim() || rowId,
        subline: personMeta?.email?.trim() || "No email on file",
        apiId: rowId,
        ungranted: false,
      });
      if (!seenApiIds.has(rowId)) {
        seenApiIds.add(rowId);
        apiTargetIds.push(rowId);
      }
      continue;
    }

    if (isPermitMeta(meta)) {
      const permitId =
        typeof meta.permitId === "string" && meta.permitId.trim().length > 0
          ? meta.permitId.trim()
          : null;
      const sublineParts = [meta.permitTypeName, meta.holderName].filter(
        (part) => typeof part === "string" && part.trim().length > 0,
      );
      const record: ResolvedSelectedRecord = {
        rowId,
        label: meta.label?.trim() || rowId,
        subline: sublineParts.join(" · "),
        apiId: permitId,
        ungranted: permitId === null,
      };
      records.push(record);
      if (permitId) {
        if (!seenApiIds.has(permitId)) {
          seenApiIds.add(permitId);
          apiTargetIds.push(permitId);
        }
      } else {
        excludedUngrantedRecords.push(record);
      }
      continue;
    }

    // Defensive fallback when metadata is absent: accept only an explicit "permit-<uuid>" key.
    let fallbackPermitId: string | null = null;
    if (rowId.startsWith("permit-")) {
      const stripped = rowId.slice("permit-".length);
      if (UUID_RE.test(stripped)) {
        fallbackPermitId = stripped;
      }
    }
    const record: ResolvedSelectedRecord = {
      rowId,
      label: rowId,
      subline: fallbackPermitId ? "Granted permit" : "No permit issued",
      apiId: fallbackPermitId,
      ungranted: fallbackPermitId === null,
    };
    records.push(record);
    if (fallbackPermitId) {
      if (!seenApiIds.has(fallbackPermitId)) {
        seenApiIds.add(fallbackPermitId);
        apiTargetIds.push(fallbackPermitId);
      }
    } else {
      excludedUngrantedRecords.push(record);
    }
  }

  return { records, apiTargetIds, excludedUngrantedRecords };
}

function buildRequestSignature(
  scope: SelectedInvoicesScope,
  activeRowIds: readonly string[],
  apiTargetIds: readonly string[],
  skipSentWithinDays: number | null,
  overrideResendWindow: boolean,
): string {
  return JSON.stringify({
    scope,
    rows: [...activeRowIds].sort(),
    ids: [...apiTargetIds].sort(),
    skipDays: skipSentWithinDays,
    override: overrideResendWindow,
  });
}

function pluralize(count: number, singular: string, plural: string): string {
  return `${count} ${count === 1 ? singular : plural}`;
}

function resolveRetryOptions(
  sessionSentTotal: number,
  initial: SendAttemptOptions,
): { options: SendAttemptOptions; enforcedOneDayWindow: boolean } {
  if (sessionSentTotal <= 0) {
    return {
      options: {
        skipSentWithinDays: initial.skipSentWithinDays,
        overrideResendWindow: initial.overrideResendWindow,
      },
      enforcedOneDayWindow: false,
    };
  }
  const usedSafeWindow = !initial.overrideResendWindow && initial.skipSentWithinDays > 0;
  return {
    options: {
      skipSentWithinDays: usedSafeWindow ? initial.skipSentWithinDays : 1,
      overrideResendWindow: false,
    },
    enforcedOneDayWindow: !usedSafeWindow,
  };
}

function SendSelectedInvoicesWorkspace({
  handoff,
  scope,
}: {
  handoff: BulkSelectionHandoff<SelectedRecordMeta>;
  scope: SelectedInvoicesScope;
}) {
  const slug = useContextSlug();
  const navigate = useNavigate();
  const flash = useFlash();
  const fe = useFormErrors();
  const noteInputId = useId();
  const skipDaysInputId = useId();
  const overrideInputId = useId();

  const fallbackReturnTo = scope === "people" ? "/console/users" : "/console/permits?tab=permits";
  const directoryLabel = scope === "people" ? "People" : "Permits";
  const safeReturnTo = isSafeInternalPath(handoff.returnTo) ? handoff.returnTo : fallbackReturnTo;

  const [activeRowIds, setActiveRowIds] = useState<string[]>(() => handoff.selectedRowIds);
  const [note, setNote] = useState("");
  const [skipDaysInput, setSkipDaysInput] = useState(String(DEFAULT_SKIP_SENT_DAYS));
  const [overrideResendWindow, setOverrideResendWindow] = useState(false);

  const [preview, setPreview] = useState<SelectedInvoicesPreview | null>(null);
  const [previewSignature, setPreviewSignature] = useState<string | null>(null);
  const [previewLoading, setPreviewLoading] = useState(false);
  const [previewError, setPreviewError] = useState<string | null>(null);
  const [previewForbidden, setPreviewForbidden] = useState(false);

  const [confirming, setConfirming] = useState(false);
  const [sending, setSending] = useState(false);
  const [sendError, setSendError] = useState<string | null>(null);
  const [result, setResult] = useState<SendSelectedInvoicesResult | null>(null);
  const [sessionSentTotal, setSessionSentTotal] = useState(0);
  const [initialSendOptions, setInitialSendOptions] = useState<SendAttemptOptions | null>(null);

  const previewManagerRef = useRef<ReturnType<typeof createAbortableRequestManager> | null>(null);
  if (previewManagerRef.current === null) {
    previewManagerRef.current = createAbortableRequestManager();
  }

  const { records, apiTargetIds, excludedUngrantedRecords } = useMemo(
    () => resolveSelectedRecords(scope, activeRowIds, handoff.metaByRowId),
    [scope, activeRowIds, handoff.metaByRowId],
  );

  const parsedSkipDays = useMemo(() => parseSkipSentWithinDays(skipDaysInput), [skipDaysInput]);
  const noteRuneCount = useMemo(() => Array.from(note).length, [note]);
  const noteTooLong = noteRuneCount > MAX_NOTE_RUNES;

  const currentSignature = useMemo(
    () =>
      buildRequestSignature(
        scope,
        activeRowIds,
        apiTargetIds,
        parsedSkipDays,
        overrideResendWindow,
      ),
    [scope, activeRowIds, apiTargetIds, parsedSkipDays, overrideResendWindow],
  );

  const allUngranted =
    scope === "permits" && apiTargetIds.length === 0 && excludedUngrantedRecords.length > 0;
  const noActiveRecords = activeRowIds.length === 0;
  const hasBatchTarget = apiTargetIds.length > 0;

  const isPreviewStale =
    hasBatchTarget &&
    preview !== null &&
    previewSignature !== null &&
    currentSignature !== previewSignature;

  const sendStarted = result !== null;
  const shouldClearOnReturn = result !== null && (result.failed === 0 || sessionSentTotal > 0);
  const hasCompletedWithoutFailures = result !== null && result.failed === 0;

  // Collapse any open confirmation step whenever inputs or selection change.
  useEffect(() => {
    setConfirming(false);
  }, [currentSignature, note]);

  // Abort any in-flight preview request on unmount.
  useEffect(() => {
    const manager = previewManagerRef.current;
    return () => {
      manager?.abort();
    };
  }, []);

  const fetchPreview = useCallback(
    async (params: {
      targetIds: readonly string[];
      signature: string;
      skipDays: number;
      override: boolean;
      noteValue: string;
    }) => {
      if (params.targetIds.length === 0) return;
      const manager = previewManagerRef.current;
      if (!manager) return;

      const handle = manager.start();
      setPreviewLoading(true);
      setPreviewError(null);
      setPreviewForbidden(false);
      fe.clearAll();

      const trimmedNote = params.noteValue.trim();
      const body: SelectedInvoicesRequest = {
        ...(scope === "people"
          ? { personIds: [...params.targetIds] }
          : { permitIds: [...params.targetIds] }),
        ...(trimmedNote ? { note: trimmedNote } : {}),
        skipSentWithinDays: params.skipDays,
        overrideResendWindow: params.override,
      };

      try {
        const { data, error, response } = await api.POST("/admin/invoices/send-selected/preview", {
          body,
          signal: handle.signal,
        });
        if (!handle.isCurrent()) return;
        setPreviewLoading(false);

        if (!response.ok || !data) {
          const msg = serverMessage(error);
          const fld = serverField(error);
          if (response.status === 403) {
            setPreviewForbidden(true);
            setPreviewError(msg ?? "You do not have permission to send invoices in this town.");
            return;
          }
          if (response.status === 400 && fld) {
            fe.setFieldError(fld, msg ?? "Check this value.");
          }
          setPreviewError(msg ?? "Could not load the invoice preview. Try again.");
          return;
        }

        setPreview(data);
        setPreviewSignature(params.signature);
        setPreviewError(null);
        setPreviewForbidden(false);
      } catch (err) {
        if (!handle.isCurrent() || isAbortError(err)) return;
        setPreviewLoading(false);
        setPreviewError("Could not load the invoice preview. Try again.");
      }
    },
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [scope],
  );

  // Auto-preview once on mount when at least one valid target exists.
  const initialTargetIdsRef = useRef(apiTargetIds);
  const initialSignatureRef = useRef(currentSignature);
  useEffect(() => {
    const initialIds = initialTargetIdsRef.current;
    if (initialIds.length === 0) return;
    void fetchPreview({
      targetIds: initialIds,
      signature: initialSignatureRef.current,
      skipDays: DEFAULT_SKIP_SENT_DAYS,
      override: false,
      noteValue: "",
    });
    return () => {
      previewManagerRef.current?.abort();
    };
  }, [fetchPreview]);

  const canRefreshPreview =
    hasBatchTarget &&
    parsedSkipDays !== null &&
    !noteTooLong &&
    !previewLoading &&
    !sending &&
    !sendStarted;

  const handleRefreshPreview = useCallback(() => {
    if (!canRefreshPreview || parsedSkipDays === null) return;
    setConfirming(false);
    setSendError(null);
    void fetchPreview({
      targetIds: apiTargetIds,
      signature: currentSignature,
      skipDays: parsedSkipDays,
      override: overrideResendWindow,
      noteValue: note,
    });
  }, [
    apiTargetIds,
    canRefreshPreview,
    currentSignature,
    fetchPreview,
    note,
    overrideResendWindow,
    parsedSkipDays,
  ]);

  function handleRemoveRow(rowId: string) {
    if (sending || sendStarted) return;
    setActiveRowIds((prev) => prev.filter((id) => id !== rowId));
    setSendError(null);
  }

  function handleRestoreOriginalBatch() {
    if (sending || sendStarted) return;
    setActiveRowIds(handoff.selectedRowIds);
    setSendError(null);
  }

  function handleCancelReturn() {
    previewManagerRef.current?.abort();
    const restoreNav = buildBulkRestoreNavigation(handoff, fallbackReturnTo);
    navigate(restoreNav.to, { state: restoreNav.state });
  }

  function handleCleanReturn() {
    previewManagerRef.current?.abort();
    clearBulkSelectionHandoff("send_invoices", slug);
    clearBulkSelectionRestore(handoff.directory, slug);
    navigate(safeReturnTo);
  }

  function handleBackClick() {
    if (shouldClearOnReturn) {
      handleCleanReturn();
    } else {
      handleCancelReturn();
    }
  }

  async function executeSend(mode: "initial" | "retry") {
    if (sending || !hasBatchTarget || noteTooLong) return;

    let attemptOptions: SendAttemptOptions;
    if (mode === "initial") {
      if (parsedSkipDays === null || !preview || isPreviewStale || preview.eligibleCount === 0) {
        return;
      }
      attemptOptions = {
        skipSentWithinDays: parsedSkipDays,
        overrideResendWindow,
      };
      setInitialSendOptions(attemptOptions);
    } else {
      const baseOptions: SendAttemptOptions = initialSendOptions ?? {
        skipSentWithinDays: parsedSkipDays ?? DEFAULT_SKIP_SENT_DAYS,
        overrideResendWindow,
      };
      attemptOptions = resolveRetryOptions(sessionSentTotal, baseOptions).options;
    }

    setSending(true);
    setSendError(null);
    fe.clearAll();

    const trimmedNote = note.trim();
    const body: SelectedInvoicesRequest = {
      ...(scope === "people" ? { personIds: [...apiTargetIds] } : { permitIds: [...apiTargetIds] }),
      ...(trimmedNote ? { note: trimmedNote } : {}),
      skipSentWithinDays: attemptOptions.skipSentWithinDays,
      overrideResendWindow: attemptOptions.overrideResendWindow,
    };

    try {
      const { data, error, response } = await api.POST("/admin/invoices/send-selected", { body });
      setSending(false);
      if (!response.ok || !data) {
        const msg = serverMessage(error);
        const fld = serverField(error);
        if (response.status === 400 && fld) {
          fe.setFieldError(fld, msg ?? "Check this value.");
        }
        setSendError(msg ?? "Could not send the selected invoices. Try again.");
        return;
      }

      const nextSessionSent = sessionSentTotal + data.sent;
      setSessionSentTotal(nextSessionSent);
      setResult(data);
      setConfirming(false);
      setSendError(null);

      if (data.failed === 0) {
        clearBulkSelectionHandoff("send_invoices", slug);
        clearBulkSelectionRestore(handoff.directory, slug);
        flash.success(`Emailed ${pluralize(data.sent, "invoice", "invoices")}.`);
      }
    } catch {
      setSending(false);
      setSendError("Could not send the selected invoices. Try again.");
    }
  }

  const skipDaysError =
    parsedSkipDays === null
      ? "Enter a whole number of days, 0 or more."
      : fe.errors.skipSentWithinDays;
  const noteError = noteTooLong
    ? "The note is too long. Use 2000 characters or fewer."
    : fe.errors.note;

  const canOpenConfirm =
    !sending &&
    !sendStarted &&
    !previewLoading &&
    !previewError &&
    !isPreviewStale &&
    hasBatchTarget &&
    parsedSkipDays !== null &&
    !noteTooLong &&
    preview !== null &&
    preview.eligibleCount > 0;

  const retryPlan =
    result !== null && result.failed > 0 && initialSendOptions
      ? resolveRetryOptions(sessionSentTotal, initialSendOptions)
      : null;

  const previewCardStatus: "ready" | "loading" | "error" =
    allUngranted || noActiveRecords
      ? "ready"
      : previewLoading && !preview
        ? "loading"
        : previewError && !preview
          ? "error"
          : "ready";

  const effectiveEligibleCount = allUngranted || noActiveRecords ? 0 : (preview?.eligibleCount ?? 0);
  const effectiveUniqueRecipients =
    allUngranted || noActiveRecords ? 0 : (preview?.uniqueRecipientCount ?? 0);
  const effectiveBalanceCents =
    allUngranted || noActiveRecords ? 0 : (preview?.totalBalanceCents ?? 0);

  return (
    <main className="tideline-surface tideline-type min-h-full p-4 sm:p-6">
      <div className="mx-auto max-w-4xl space-y-5">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <button
            type="button"
            onClick={handleBackClick}
            className="inline-flex min-h-11 items-center rounded-xs text-sm font-medium text-tideline-slate transition-colors hover:text-tideline-abyss hover:underline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta motion-reduce:transition-none"
          >
            {`← Back to ${directoryLabel}`}
          </button>
          <div className="flex flex-wrap items-center gap-2 text-xs text-tideline-slate">
            <span className="inline-flex items-center rounded-full border border-tideline-line bg-tideline-paper px-2.5 py-1 font-medium text-tideline-abyss">
              {directoryLabel}
            </span>
            <span className="tideline-tabular inline-flex items-center rounded-full border border-tideline-line bg-tideline-paper px-2.5 py-1 font-medium text-tideline-abyss">
              {pluralize(activeRowIds.length, "selected record", "selected records")}
            </span>
            {scope === "permits" && (
              <span className="tideline-tabular inline-flex items-center rounded-full border border-tideline-line bg-tideline-deep px-2.5 py-1 text-tideline-slate">
                {pluralize(apiTargetIds.length, "granted permit", "granted permits")}
              </span>
            )}
          </div>
        </div>

        <header className="space-y-1">
          <h1 className="text-2xl font-semibold tracking-tight text-tideline-abyss">
            Send selected invoices
          </h1>
          <p className="text-sm text-tideline-slate">
            Review eligible open invoices, exclusions, and resend rules before sending any email.
          </p>
        </header>

        <DetailsCard
          title={`Selected ${directoryLabel.toLowerCase()}`}
          action={
            activeRowIds.length < handoff.selectedRowIds.length && !sendStarted ? (
              <button
                type="button"
                onClick={handleRestoreOriginalBatch}
                disabled={sending}
                className={COMPACT_ACTION_CLASS}
              >
                Restore all selected
              </button>
            ) : undefined
          }
        >
          {noActiveRecords ? (
            <div className="space-y-3">
              <Notice kind="info">
                All selected records were removed from this review batch. Restore them or cancel to
                return with your previous selection.
              </Notice>
            </div>
          ) : (
            <ul
              aria-label={`Selected ${directoryLabel.toLowerCase()}`}
              className="max-h-56 divide-y divide-tideline-line overflow-y-auto"
            >
              {records.map((rec) => (
                <li
                  key={rec.rowId}
                  className="flex flex-wrap items-center justify-between gap-2 py-2.5 first:pt-0 last:pb-0"
                >
                  <div className="min-w-0">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="font-medium text-tideline-abyss break-words">
                        {rec.label}
                      </span>
                      {rec.ungranted && (
                        <span className="inline-flex items-center rounded-full border border-tideline-line bg-tideline-fog px-2 py-0.5 text-xs font-medium text-tideline-slate">
                          No permit issued
                        </span>
                      )}
                    </div>
                    {rec.subline && (
                      <div className="text-xs text-tideline-slate break-words">{rec.subline}</div>
                    )}
                  </div>
                  {!sendStarted && (
                    <button
                      type="button"
                      onClick={() => handleRemoveRow(rec.rowId)}
                      disabled={sending}
                      aria-label={`Remove ${rec.label}`}
                      className={COMPACT_ACTION_CLASS}
                    >
                      Remove
                    </button>
                  )}
                </li>
              ))}
            </ul>
          )}
        </DetailsCard>

        <DetailsCard
          title="Invoice preview"
          status={previewCardStatus}
          loadingMessage="Checking open invoices for your selection…"
          errorMessage={previewError ?? "Could not load the invoice preview."}
          onRetry={previewForbidden ? undefined : handleRefreshPreview}
          action={
            isPreviewStale ? (
              <StateGlyph state="asked_for" label="Preview out of date" size="sm" />
            ) : previewLoading && preview ? (
              <span role="status" className="text-xs text-tideline-slate">
                Refreshing preview…
              </span>
            ) : preview && effectiveEligibleCount > 0 ? (
              <StateGlyph state="held" label="Preview current" size="sm" />
            ) : !previewLoading && !previewError ? (
              <StateGlyph state="open" label="No eligible invoices" size="sm" />
            ) : undefined
          }
        >
          <div className="space-y-4">
            {isPreviewStale && (
              <Notice kind="info">
                <div className="flex flex-wrap items-center justify-between gap-3">
                  <span>
                    Selection or resend options changed. Refresh the preview before sending.
                  </span>
                  <button
                    type="button"
                    onClick={handleRefreshPreview}
                    disabled={!canRefreshPreview}
                    className={COMPACT_ACTION_CLASS}
                  >
                    Refresh preview
                  </button>
                </div>
              </Notice>
            )}

            {previewError && preview && (
              <div role="alert">
                <Notice kind="error">
                  <div className="flex flex-wrap items-center justify-between gap-3">
                    <span>{previewError}</span>
                    {!previewForbidden && (
                      <button
                        type="button"
                        onClick={handleRefreshPreview}
                        disabled={!canRefreshPreview}
                        className={COMPACT_ACTION_CLASS}
                      >
                        Retry
                      </button>
                    )}
                  </div>
                </Notice>
              </div>
            )}

            <dl
              aria-label="Preview totals"
              className="grid grid-cols-1 gap-3 sm:grid-cols-3"
            >
              <div className="rounded-lg border border-tideline-line bg-tideline-deep p-3">
                <dt className="text-xs font-medium text-tideline-slate">Eligible invoices</dt>
                <dd className="tideline-tabular mt-1 text-2xl font-semibold text-tideline-abyss">
                  {effectiveEligibleCount}
                </dd>
              </div>
              <div className="rounded-lg border border-tideline-line bg-tideline-deep p-3">
                <dt className="text-xs font-medium text-tideline-slate">Unique recipients</dt>
                <dd className="tideline-tabular mt-1 text-2xl font-semibold text-tideline-abyss">
                  {effectiveUniqueRecipients}
                </dd>
              </div>
              <div className="rounded-lg border border-tideline-line bg-tideline-deep p-3">
                <dt className="text-xs font-medium text-tideline-slate">Total balance due</dt>
                <dd className="tideline-tabular mt-1 text-2xl font-semibold text-tideline-abyss">
                  {money(effectiveBalanceCents)}
                </dd>
              </div>
            </dl>

            <div className="space-y-2">
              <h3 className="text-xs font-semibold tracking-wider text-tideline-slate uppercase">
                Exclusions and skips
              </h3>
              <dl className="divide-y divide-tideline-line rounded-lg border border-tideline-line bg-tideline-paper px-3 text-sm">
                <div className="flex items-center justify-between gap-3 py-2">
                  <dt className="text-tideline-slate">
                    {preview?.overrideResendWindow
                      ? "Skipped (resend window overridden)"
                      : `Skipped (emailed within ${preview?.skipSentWithinDays ?? parsedSkipDays ?? DEFAULT_SKIP_SENT_DAYS} days)`}
                  </dt>
                  <dd className="tideline-tabular font-medium text-tideline-abyss">
                    {allUngranted || noActiveRecords ? 0 : (preview?.skippedRecentlySentCount ?? 0)}
                  </dd>
                </div>
                <div className="flex items-center justify-between gap-3 py-2">
                  <dt className="text-tideline-slate">Excluded (missing email address)</dt>
                  <dd className="tideline-tabular font-medium text-tideline-abyss">
                    {allUngranted || noActiveRecords
                      ? 0
                      : (preview?.excludedMissingEmailCount ?? 0)}
                  </dd>
                </div>
                <div className="flex items-center justify-between gap-3 py-2">
                  <dt className="text-tideline-slate">Excluded (paid or $0.00 balance)</dt>
                  <dd className="tideline-tabular font-medium text-tideline-abyss">
                    {allUngranted || noActiveRecords
                      ? 0
                      : (preview?.excludedZeroBalanceCount ?? 0)}
                  </dd>
                </div>
                <div className="flex items-center justify-between gap-3 py-2">
                  <dt className="text-tideline-slate">Excluded (voided invoices)</dt>
                  <dd className="tideline-tabular font-medium text-tideline-abyss">
                    {allUngranted || noActiveRecords ? 0 : (preview?.excludedVoidedCount ?? 0)}
                  </dd>
                </div>
                {scope === "permits" && excludedUngrantedRecords.length > 0 && (
                  <div className="flex items-center justify-between gap-3 py-2">
                    <dt className="text-tideline-slate">
                      Ungranted applications (no permit issued)
                    </dt>
                    <dd className="tideline-tabular font-medium text-tideline-abyss">
                      {excludedUngrantedRecords.length}
                    </dd>
                  </div>
                )}
              </dl>
            </div>

            {scope === "permits" && (
              <p className="text-xs text-tideline-slate">
                Shared invoices across selected permits are counted and emailed once.
              </p>
            )}

            {allUngranted && (
              <Notice kind="info">
                None of the selected rows have a granted permit yet. Issue a permit before emailing
                permit invoices, or cancel to adjust your selection.
              </Notice>
            )}

            {!allUngranted &&
              !noActiveRecords &&
              preview &&
              !isPreviewStale &&
              preview.eligibleCount === 0 && (
                <Notice kind="info">
                  {preview.skippedRecentlySentCount > 0 && !overrideResendWindow
                    ? `No open invoices are eligible right now because ${pluralize(
                        preview.skippedRecentlySentCount,
                        "invoice was",
                        "invoices were",
                      )} emailed within the last ${preview.skipSentWithinDays} days. Turn on Override resend window and refresh the preview to include them.`
                    : "No open invoices with a balance due and a recipient email match this selection."}
                </Notice>
              )}
          </div>
        </DetailsCard>

        <DetailsCard title="Email options">
          <FormShell
            aria-label="Invoice email options"
            onSubmit={(e) => {
              e?.preventDefault();
              handleRefreshPreview();
            }}
            className="space-y-4"
          >
            <div>
              <label
                htmlFor={noteInputId}
                className="mb-1 block text-sm font-medium text-tideline-abyss"
              >
                Note (optional, shown above each invoice)
              </label>
              <textarea
                id={noteInputId}
                rows={3}
                value={note}
                disabled={sending || sendStarted}
                onChange={(e) => {
                  setNote(e.target.value);
                  fe.clearField("note");
                }}
                placeholder="For example: Season fees are due before launch."
                className={`w-full rounded-lg border bg-tideline-paper px-3 py-2 text-sm text-tideline-abyss focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta disabled:opacity-60 ${fieldBorder(
                  noteError,
                )}`}
              />
              <div className="mt-1 flex flex-wrap items-center justify-between gap-2 text-xs">
                <span className="text-tideline-slate">
                  The harbormaster note appears at the top of every email in this batch.
                </span>
                <span
                  className={`tideline-tabular ${
                    noteTooLong ? "font-semibold text-red-600" : "text-tideline-slate"
                  }`}
                >
                  {`${noteRuneCount} / ${MAX_NOTE_RUNES}`}
                </span>
              </div>
              <FieldError msg={noteError} />
            </div>

            <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
              <div>
                <label
                  htmlFor={skipDaysInputId}
                  className="mb-1 block text-sm font-medium text-tideline-abyss"
                >
                  Skip invoices emailed within (days)
                </label>
                <input
                  id={skipDaysInputId}
                  type="number"
                  min={0}
                  step={1}
                  inputMode="numeric"
                  value={skipDaysInput}
                  disabled={sending || sendStarted}
                  onChange={(e) => {
                    setSkipDaysInput(e.target.value);
                    fe.clearField("skipSentWithinDays");
                  }}
                  className={`min-h-11 w-full rounded-lg border bg-tideline-paper px-3 py-2 text-sm text-tideline-abyss tideline-tabular focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta disabled:opacity-60 ${fieldBorder(
                    skipDaysError,
                  )}`}
                />
                <p className="mt-1 text-xs text-tideline-slate">
                  Enter 0 to include invoices emailed today.
                </p>
                <FieldError msg={skipDaysError} />
              </div>

              <div className="flex items-start sm:pt-6">
                <label
                  htmlFor={overrideInputId}
                  className="inline-flex min-h-11 cursor-pointer items-center gap-2.5 text-sm text-tideline-abyss"
                >
                  <input
                    id={overrideInputId}
                    type="checkbox"
                    checked={overrideResendWindow}
                    disabled={sending || sendStarted}
                    onChange={(e) => setOverrideResendWindow(e.target.checked)}
                    className="h-4 w-4 rounded border-tideline-line accent-tideline-magenta"
                  />
                  <span>Override resend window (send even if emailed recently)</span>
                </label>
              </div>
            </div>

            {!sendStarted && (
              <div className="flex flex-wrap items-center gap-3 pt-1">
                <button
                  type="submit"
                  disabled={!canRefreshPreview}
                  className={SECONDARY_BUTTON_CLASS}
                >
                  {previewLoading
                    ? "Refreshing…"
                    : isPreviewStale
                      ? "Update preview"
                      : "Refresh preview"}
                </button>
              </div>
            )}
          </FormShell>
        </DetailsCard>

        {result ? (
          <DetailsCard
            title="Delivery result"
            action={
              result.failed === 0 ? (
                <StateGlyph state="held" label="Complete" size="sm" />
              ) : (
                <StateGlyph state="lapses_soon" label="Some deliveries failed" size="sm" />
              )
            }
          >
            <div className="space-y-4">
              {hasCompletedWithoutFailures ? (
                <Notice kind="success">
                  {`Finished sending invoices. Emailed ${pluralize(
                    result.sent,
                    "invoice",
                    "invoices",
                  )}.`}
                </Notice>
              ) : (
                <div role="alert">
                  <Notice kind="error">
                    {`${pluralize(result.failed, "invoice", "invoices")} failed to send. ${pluralize(
                      result.sent,
                      "invoice was",
                      "invoices were",
                    )} emailed in this attempt.`}
                  </Notice>
                </div>
              )}

              {sendError && (
                <div role="alert">
                  <Notice kind="error">{sendError}</Notice>
                </div>
              )}

              <dl
                aria-label="Delivery counts"
                className="grid grid-cols-2 gap-3 sm:grid-cols-3"
              >
                <div className="rounded-lg border border-tideline-line bg-tideline-deep p-3">
                  <dt className="text-xs text-tideline-slate">Sent</dt>
                  <dd className="tideline-tabular mt-1 text-xl font-semibold text-tideline-abyss">
                    {result.sent}
                  </dd>
                </div>
                <div className="rounded-lg border border-tideline-line bg-tideline-deep p-3">
                  <dt className="text-xs text-tideline-slate">Skipped (recently sent)</dt>
                  <dd className="tideline-tabular mt-1 text-xl font-semibold text-tideline-abyss">
                    {result.skipped}
                  </dd>
                </div>
                <div className="rounded-lg border border-tideline-line bg-tideline-deep p-3">
                  <dt className="text-xs text-tideline-slate">Failed</dt>
                  <dd
                    className={`tideline-tabular mt-1 text-xl font-semibold ${
                      result.failed > 0 ? "text-tideline-magenta" : "text-tideline-abyss"
                    }`}
                  >
                    {result.failed}
                  </dd>
                </div>
                <div className="rounded-lg border border-tideline-line bg-tideline-deep p-3">
                  <dt className="text-xs text-tideline-slate">Not emailed (missing email)</dt>
                  <dd className="tideline-tabular mt-1 text-xl font-semibold text-tideline-abyss">
                    {result.notEmailed}
                  </dd>
                </div>
                <div className="rounded-lg border border-tideline-line bg-tideline-deep p-3">
                  <dt className="text-xs text-tideline-slate">Excluded (paid or $0.00)</dt>
                  <dd className="tideline-tabular mt-1 text-xl font-semibold text-tideline-abyss">
                    {result.excludedZeroBalance}
                  </dd>
                </div>
                <div className="rounded-lg border border-tideline-line bg-tideline-deep p-3">
                  <dt className="text-xs text-tideline-slate">Excluded (voided)</dt>
                  <dd className="tideline-tabular mt-1 text-xl font-semibold text-tideline-abyss">
                    {result.excludedVoided}
                  </dd>
                </div>
              </dl>

              {retryPlan?.enforcedOneDayWindow && (
                <Notice kind="info">
                  Retry uses a 1-day resend window so invoices already sent are not emailed again.
                  If a failed invoice was already emailed earlier today, resend it from Payments.
                </Notice>
              )}

              <div className="flex flex-wrap items-center gap-3">
                {result.failed > 0 && (
                  <button
                    type="button"
                    disabled={sending}
                    onClick={() => void executeSend("retry")}
                    className={PRIMARY_BUTTON_CLASS}
                  >
                    {sending ? "Retrying…" : "Retry failed invoices"}
                  </button>
                )}
                <button
                  type="button"
                  disabled={sending}
                  onClick={handleBackClick}
                  className={SECONDARY_BUTTON_CLASS}
                >
                  {`Back to ${directoryLabel}`}
                </button>
              </div>
            </div>
          </DetailsCard>
        ) : (
          <DetailsCard title="Confirm and send">
            <div className="space-y-4">
              {sendError && (
                <div role="alert">
                  <Notice kind="error">{sendError}</Notice>
                </div>
              )}

              {confirming && preview && !isPreviewStale ? (
                <div
                  role="alert"
                  className="space-y-3 rounded-lg border border-tideline-magenta/40 bg-tideline-deep p-4"
                >
                  <p className="text-sm font-medium text-tideline-abyss">
                    {`Send ${pluralize(preview.eligibleCount, "open invoice", "open invoices")} totaling `}
                    <span className="tideline-tabular font-semibold">
                      {money(preview.totalBalanceCents)}
                    </span>
                    {` to ${pluralize(preview.uniqueRecipientCount, "unique recipient", "unique recipients")}?`}
                  </p>
                  {(overrideResendWindow || parsedSkipDays === 0) && (
                    <p className="text-xs text-tideline-slate">
                      Recently emailed invoices are included in this send.
                    </p>
                  )}
                  <div className="flex flex-wrap items-center gap-3">
                    <button
                      type="button"
                      disabled={sending}
                      onClick={() => void executeSend("initial")}
                      className={PRIMARY_BUTTON_CLASS}
                    >
                      {sending ? "Sending…" : "Confirm and send"}
                    </button>
                    <button
                      type="button"
                      disabled={sending}
                      onClick={() => setConfirming(false)}
                      className={SECONDARY_BUTTON_CLASS}
                    >
                      Go back
                    </button>
                    <button
                      type="button"
                      disabled={sending}
                      onClick={handleCancelReturn}
                      className={SECONDARY_BUTTON_CLASS}
                    >
                      Cancel
                    </button>
                  </div>
                </div>
              ) : (
                <div className="flex flex-wrap items-center gap-3">
                  <button
                    type="button"
                    disabled={!canOpenConfirm}
                    onClick={() => {
                      setSendError(null);
                      setConfirming(true);
                    }}
                    className={PRIMARY_BUTTON_CLASS}
                  >
                    {preview && !isPreviewStale && preview.eligibleCount > 0
                      ? `Review and send ${pluralize(
                          preview.eligibleCount,
                          "invoice",
                          "invoices",
                        )} (${money(preview.totalBalanceCents)})`
                      : "Review and send invoices"}
                  </button>
                  <button
                    type="button"
                    disabled={sending}
                    onClick={handleCancelReturn}
                    className={SECONDARY_BUTTON_CLASS}
                  >
                    Cancel
                  </button>
                </div>
              )}
            </div>
          </DetailsCard>
        )}
      </div>
    </main>
  );
}

export default function SendSelectedInvoicesPage() {
  usePageTitle("Send selected invoices");
  const tenant = useTenant();
  const slug = useContextSlug();
  const location = useLocation();

  const handoff = useMemo(
    () => readBulkSelectionHandoff<SelectedRecordMeta>("send_invoices", slug, location.state),
    [slug, location.state],
  );

  const scope: SelectedInvoicesScope | null =
    handoff?.directory === "people"
      ? "people"
      : handoff?.directory === "permits"
        ? "permits"
        : null;

  if (!tenant || !handoff || !scope || handoff.selectedRowIds.length === 0) {
    return (
      <main className="tideline-surface tideline-type min-h-full p-4 sm:p-6">
        <div className="mx-auto max-w-4xl space-y-5">
          <header className="space-y-1">
            <h1 className="text-2xl font-semibold tracking-tight text-tideline-abyss">
              Send selected invoices
            </h1>
            <p className="text-sm text-tideline-slate">
              Select people or permits on desktop first to review their open invoices.
            </p>
          </header>

          <DetailsCard title="No records selected">
            <Notice kind="info">
              {tenant
                ? "No selected people or permits were found for this review. Choose rows from People or Permits and select Send invoices."
                : "Open a town before sending selected invoices."}
            </Notice>
            <div className="flex flex-wrap items-center gap-3">
              {tenant ? (
                <>
                  <Link to="/console/users" className={PRIMARY_BUTTON_CLASS}>
                    Open People
                  </Link>
                  <Link to="/console/permits?tab=permits" className={SECONDARY_BUTTON_CLASS}>
                    Open Permits
                  </Link>
                </>
              ) : (
                <Link to="/console" className={SECONDARY_BUTTON_CLASS}>
                  Open console
                </Link>
              )}
            </div>
          </DetailsCard>
        </div>
      </main>
    );
  }

  return <SendSelectedInvoicesWorkspace key={handoff.id} handoff={handoff} scope={scope} />;
}
