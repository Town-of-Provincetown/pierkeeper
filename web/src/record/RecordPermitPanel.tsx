import { useEffect, useState } from "react";
import type { components } from "@harbor/core";
import { api } from "../auth/csrf";
import { apiCall } from "../lib/apiCall";
import { formatPeriod, money } from "../lib/format";
import { useFlash } from "../flash/FlashProvider";
import { PaymentBadge } from "../ui/RecordCard";
import { InvoiceRow } from "../invoice/InvoiceRow";
import { PermitActions } from "../ui/PermitActions";
import { DetailsCard } from "../tideline/DetailsLayout";
import { StateGlyph } from "../tideline/StateGlyph";

type PermitView = components["schemas"]["PermitView"];
type Invoice = components["schemas"]["Invoice"];

// RecordPermitPanel is the permit-and-payments part of the harbormaster's record page. The
// record is one permit at every stage, so this panel is where its permit number, its
// status, its money and every action on them live: assign the number, revoke the permit,
// and, per invoice, record a payment, void, resend, or refund (refund only, or refund and
// cancel). Data comes from the same PermitView the boater's page reads, plus each invoice.
export function RecordPermitPanel({
  view,
  onChanged,
}: {
  view: PermitView;
  brand?: string;
  onChanged: () => Promise<void> | void;
}) {
  const flash = useFlash();
  const [invoices, setInvoices] = useState<Invoice[]>([]);
  const [numberDraft, setNumberDraft] = useState("");

  const invoiceIds = [...new Set((view.charges ?? []).map((c) => c.invoiceId).filter((x): x is string => !!x))];
  const idsKey = invoiceIds.join(",");
  const chargesKey = (view.charges ?? []).map((c) => `${c.id}:${c.status}`).join(",");
  useEffect(() => {
    let live = true;
    void Promise.all(idsKey ? idsKey.split(",").map((id) => api.GET("/invoices/{id}", { params: { path: { id } } })) : []).then(
      (res) => {
        if (live) setInvoices(res.map((r) => r.data).filter((d): d is Invoice => !!d));
      },
    );
    return () => {
      live = false;
    };
  }, [idsKey, chargesKey]);

  const granted = view.phase === "granted";
  const permitId = view.permitId ?? undefined;
  const active = granted && view.status === "active";
  const pendingNumber = active && !view.permitNumber;
  const paidCents = (view.charges ?? [])
    .filter((c) => c.status === "paid" && c.kind !== "convenience_fee")
    .reduce((n, c) => n + c.amountCents, 0);

  async function assignNumber() {
    if (!permitId || !numberDraft.trim()) return;
    await apiCall(
      () =>
        api.POST("/admin/permits/{id}/assign-number", {
          params: { path: { id: permitId } },
          body: { permitNumber: numberDraft.trim() },
        }),
      {
        flash,
        success: "Permit number assigned.",
        onSuccess: () => {
          setNumberDraft("");
          void onChanged();
        },
      },
    );
  }

  return (
    <DetailsCard
      title="Permit & payments"
      headingId="permit-panel-heading"
      action={<PaymentBadge state={view.paymentState} balanceCents={view.balanceCents} />}
      className="space-y-4"
    >
      {granted ? (
        <div className="flex flex-wrap items-center gap-x-4 gap-y-2 text-sm">
          {pendingNumber && (
            <span className="inline-flex items-center rounded-full border border-tideline-magenta/30 bg-tideline-magenta/10 px-2 py-0.5">
              <StateGlyph state="asked_for" label="Permit number pending" size="sm" />
            </span>
          )}
          {(view.periodStart || view.periodEnd) && (
            <span className="tideline-tabular text-tideline-slate">
              {formatPeriod(view.periodStart, view.periodEnd)}
            </span>
          )}
          {pendingNumber && (
            <span className="flex flex-wrap items-center gap-2">
              <input
                value={numberDraft}
                onChange={(e) => setNumberDraft(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === "Enter") void assignNumber();
                }}
                placeholder="Permit number"
                aria-label="Assign permit number"
                className="min-h-11 rounded-lg border border-tideline-line bg-tideline-paper px-3 py-1.5 tideline-mono text-sm text-tideline-abyss placeholder:text-tideline-muted focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta sm:min-h-9"
              />
              <button
                type="button"
                disabled={!numberDraft.trim()}
                onClick={() => void assignNumber()}
                className="inline-flex min-h-11 items-center justify-center rounded-lg bg-tideline-magenta px-3.5 py-1.5 text-xs font-semibold text-white transition-colors hover:bg-tideline-magenta-hover focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta disabled:opacity-40 sm:min-h-9 motion-reduce:transition-none"
              >
                Assign #
              </button>
            </span>
          )}
          {active && permitId && (
            <PermitActions
              permitId={permitId}
              paymentState={view.paymentState}
              paidCents={paidCents}
              revokeLabel="Revoke permit"
              onDone={() => void onChanged()}
            />
          )}
        </div>
      ) : (
        <p className="tideline-tabular text-sm text-tideline-slate">
          Not a permit yet. Approving it issues the permit and raises its fee
          {view.estimatedFeeCents != null ? ` (${money(view.estimatedFeeCents)})` : ""}.
        </p>
      )}

      {invoices.length > 0 ? (
        <ul className="space-y-2.5" aria-label="Invoices">
          {invoices.map((inv) => (
            <InvoiceRow key={inv.id} invoice={inv} onChange={onChanged} tideline />
          ))}
        </ul>
      ) : (
        (view.charges ?? []).length === 0 && <p className="text-sm text-tideline-muted">No charges yet.</p>
      )}
    </DetailsCard>
  );
}
