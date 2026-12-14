import { useEffect, useState } from "react";
import { Link, useLocation } from "react-router";
import type { components } from "@harbor/core";
import { api } from "../auth/csrf";
import { useFlash } from "../flash/FlashProvider";
import { apiCall } from "../lib/apiCall";
import { formatDay, money, paymentMethodLabel, periodLabel } from "../lib/format";
import { HarborMap } from "../map/HarborMap";
import type { MapData } from "../map/useMapData";
import { ChargeStatusBadge } from "../pages/MyApplications";
import { InvoicePayPanel } from "../invoice/InvoicePayPanel";
import { PaymentBadge } from "../ui/RecordCard";
import { DetailsCard } from "../tideline/DetailsLayout";
import { StateGlyph } from "../tideline/StateGlyph";

type PermitView = components["schemas"]["PermitView"];
type Charge = components["schemas"]["Charge"];

type PayState = "unbilled" | "open" | "paid" | "refunded" | "void";

const BALANCE_LABEL: Record<PayState, string> = {
  open: "Balance due",
  paid: "Balance",
  refunded: "Refunded",
  void: "Cancelled",
  unbilled: "Nothing due yet",
};
const BALANCE_VALUE: Record<PayState, string> = {
  open: "$0.00",
  paid: "Paid up — $0.00",
  refunded: "Refunded in full",
  void: "$0.00",
  unbilled: "$0.00",
};
const BALANCE_CLASS: Record<PayState, string> = {
  open: "text-tideline-magenta",
  paid: "text-tideline-abyss",
  refunded: "text-tideline-slate",
  void: "text-tideline-slate",
  unbilled: "text-tideline-slate",
};

const LINK_CLASS =
  "inline-flex min-h-11 items-center rounded-xs font-medium text-tideline-abyss underline decoration-tideline-line underline-offset-3 transition-colors hover:text-tideline-magenta-hover hover:decoration-tideline-magenta-hover focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta sm:min-h-0 motion-reduce:transition-none";

// RecordCost is what the permit costs and what the holder has paid, owes, or had refunded.
export function RecordCost({
  view,
  onPaid,
}: {
  view: PermitView;
  brand?: string;
  onPaid?: () => void | Promise<void>;
}) {
  const location = useLocation();
  const owedNow = [
    ...new Set(
      (view.charges ?? [])
        .filter((c) => c.status === "owed" && c.invoiceId)
        .map((c) => c.invoiceId as string),
    ),
  ];
  const [owedInvoices, setOwedInvoices] = useState<string[]>(owedNow);
  const owedKey = owedNow.join(",");
  useEffect(() => {
    setOwedInvoices((cur) => [...new Set([...cur, ...(owedKey ? owedKey.split(",") : [])])]);
  }, [owedKey]);

  const granted = view.phase === "granted";
  const charges = view.charges ?? [];
  const payState: PayState = (view.paymentState as PayState | undefined) ?? "unbilled";

  return (
    <div id="record-cost">
      <DetailsCard
        title="Cost"
        headingId="cost-heading"
        action={<PaymentBadge state={view.paymentState} balanceCents={view.balanceCents} />}
        className="divide-y divide-tideline-line p-0"
      >
        {view.estimatedFeeCents != null && view.estimatedFeeCents > 0 && (
          <div className="flex flex-wrap items-baseline justify-between gap-2 px-4 py-3">
            <span className="text-sm font-medium text-tideline-slate">
              {granted ? "Permit fee" : "Estimated cost"}
            </span>
            <span className="text-right">
              <span className="block tideline-tabular text-sm font-semibold text-tideline-abyss">
                {money(view.estimatedFeeCents)}
                {view.billingPeriod ? ` / ${periodLabel(view.billingPeriod)}` : ""}
              </span>
              {view.pricingMode === "per_foot" && view.priceCents != null && (
                <span className="block tideline-tabular text-xs text-tideline-muted">
                  {money(view.priceCents)} per foot
                  {view.vesselLoaFt != null ? ` × ${view.vesselLoaFt} ft` : ""}
                  {view.minimumChargeCents != null && view.minimumChargeCents > 0
                    ? ` · minimum ${money(view.minimumChargeCents)}`
                    : ""}
                </span>
              )}
            </span>
          </div>
        )}

        <div className="flex flex-wrap items-baseline justify-between gap-2 px-4 py-3">
          <span className="text-sm font-medium text-tideline-slate">{BALANCE_LABEL[payState]}</span>
          <span className={`tideline-tabular text-xl font-bold ${BALANCE_CLASS[payState]}`}>
            {payState === "open" && view.balanceCents > 0 ? money(view.balanceCents) : BALANCE_VALUE[payState]}
          </span>
        </div>

        {charges.length === 0 ? (
          <p className="px-4 py-3 text-sm text-tideline-slate">
            {granted
              ? "No charges for this permit."
              : "The harbormaster raises this fee when your application is approved. There is nothing to pay yet."}
          </p>
        ) : (
          <ul className="divide-y divide-tideline-line">
            {charges.map((c: Charge) => (
              <li key={c.id} className="px-4 py-3">
                <div className="flex items-center justify-between gap-3">
                  <span
                    className={`font-medium ${
                      c.status === "void" ? "text-tideline-muted line-through" : "text-tideline-abyss"
                    }`}
                  >
                    {c.description}
                  </span>
                  <div className="flex shrink-0 items-center gap-2">
                    <span
                      className={`tideline-tabular ${
                        c.status === "void" ? "text-tideline-muted line-through" : "text-tideline-abyss"
                      }`}
                    >
                      {money(c.amountCents)}
                    </span>
                    <ChargeStatusBadge status={c.status} />
                  </div>
                </div>
                {c.status === "owed" && (
                  <div className="mt-1 text-xs text-tideline-slate">
                    {c.invoiceId ? (
                      <>
                        Pay it below, or{" "}
                        <Link
                          to={`/invoices/${c.invoiceId}`}
                          state={{ from: location.pathname + location.search }}
                          className={LINK_CLASS}
                        >
                          open the invoice
                        </Link>
                        .
                      </>
                    ) : (
                      "Pay your harbormaster directly (check or cash)."
                    )}
                  </div>
                )}
                {c.status === "paid" && (c.method || c.paidAt) && (
                  <div className="mt-1 tideline-tabular text-xs text-tideline-muted">
                    Paid{c.method ? ` by ${paymentMethodLabel(c.method, c.cardBrand, c.cardLast4)}` : ""}
                    {c.paidAt ? ` on ${new Date(c.paidAt).toLocaleDateString()}` : ""}
                  </div>
                )}
              </li>
            ))}
          </ul>
        )}

        {owedInvoices.length > 0 && (
          <div className="space-y-3 p-4">
            {owedInvoices.map((id) => (
              <InvoicePayPanel
                key={id}
                invoiceId={id}
                returnTo={location.pathname + location.search}
                onChanged={onPaid}
              />
            ))}
          </div>
        )}
      </DetailsCard>
    </div>
  );
}

const RENEWAL_LEAD_DAYS = 30;

function parseISODay(day?: string | null): Date | null {
  if (!day) return null;
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(day);
  if (!m) return null;
  return new Date(Number(m[1]), Number(m[2]) - 1, Number(m[3]));
}

function addDaysISO(day: string, days: number): string | null {
  const d = parseISODay(day);
  if (!d) return null;
  d.setDate(d.getDate() + days);
  const y = d.getFullYear();
  const m = String(d.getMonth() + 1).padStart(2, "0");
  const dd = String(d.getDate()).padStart(2, "0");
  return `${y}-${m}-${dd}`;
}

export function permitRenewalTiming(view: PermitView): {
  isInGrace: boolean;
  isLapsesSoon: boolean;
  graceEndISO: string | null;
  expired: boolean;
} {
  const now = new Date();
  const today = new Date(now.getFullYear(), now.getMonth(), now.getDate());
  const endDate = parseISODay(view.periodEnd);
  const graceDays = view.renewalGraceDays ?? 0;
  const graceEndDate = endDate
    ? new Date(endDate.getFullYear(), endDate.getMonth(), endDate.getDate() + graceDays)
    : null;
  const graceEndISO = view.periodEnd && graceDays > 0 ? addDaysISO(view.periodEnd, graceDays) : null;
  const daysUntilExpiry = endDate ? Math.round((endDate.getTime() - today.getTime()) / 86_400_000) : null;

  const isInGrace =
    view.phase === "granted" &&
    view.status === "active" &&
    !!view.renewable &&
    !!view.renewableNow &&
    !!endDate &&
    !!graceEndDate &&
    today > endDate &&
    today <= graceEndDate;
  const isLapsesSoon =
    view.phase === "granted" &&
    view.status === "active" &&
    !!view.renewable &&
    !!view.renewableNow &&
    daysUntilExpiry !== null &&
    daysUntilExpiry >= 0 &&
    daysUntilExpiry <= RENEWAL_LEAD_DAYS;

  return {
    isInGrace,
    isLapsesSoon,
    graceEndISO,
    expired: Boolean(endDate && today > endDate),
  };
}

// RenewPanel lets the holder renew a renewable granted permit inside its renewal window.
export function RenewPanel({
  view,
  onRenewed,
}: {
  view: PermitView;
  brand?: string;
  onRenewed: () => void;
}) {
  const flash = useFlash();
  const [renewing, setRenewing] = useState(false);
  const granted = view.phase === "granted";
  if (!granted || !view.renewable) return null;

  const { isInGrace, isLapsesSoon, graceEndISO, expired } = permitRenewalTiming(view);
  const isActionable = isInGrace || isLapsesSoon;

  async function renew() {
    if (!view.permitId) return;
    setRenewing(true);
    await apiCall(() => api.POST("/permits/{id}/renew", { params: { path: { id: view.permitId as string } } }), {
      flash,
      success: "Renewed — your harbormaster will assign your new permit number.",
      errors: { 409: "This permit can't be renewed right now (the renewal window is closed)." },
      onSuccess: onRenewed,
    });
    setRenewing(false);
  }

  return (
    <section id="record-renew" aria-label="Permit renewal" className="min-w-0 space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h2 className="text-base font-semibold tracking-tight text-tideline-abyss">Renewal</h2>
      </div>
      <div
        className={`rounded-xl border border-tideline-line bg-tideline-paper p-4 flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between ${
          isActionable ? "border-l-[3px] border-l-tideline-magenta" : ""
        }`}
      >
        <div className="min-w-0 space-y-1.5 text-sm text-tideline-slate">
          {isInGrace && <StateGlyph state="in_grace" label="In grace" size="sm" />}
          {isLapsesSoon && <StateGlyph state="lapses_soon" label="Lapses soon" size="sm" />}
          <p>
            {view.periodEnd ? (
              isInGrace ? (
                <>
                  Expired{" "}
                  <span className="tideline-tabular font-medium text-tideline-abyss">{formatDay(view.periodEnd)}</span>.{" "}
                  {graceEndISO && (
                    <>
                      Grace period ends{" "}
                      <span className="tideline-tabular font-medium text-tideline-abyss">{formatDay(graceEndISO)}</span>.{" "}
                    </>
                  )}
                  Renew now to keep your permit; your harbormaster then assigns a new permit number.
                </>
              ) : (
                <>
                  {expired ? "Expired " : "Expires "}
                  <span className="tideline-tabular font-medium text-tideline-abyss">{formatDay(view.periodEnd)}</span>.{" "}
                  Renewing extends your term; your harbormaster then assigns a new permit number.
                </>
              )
            ) : (
              "No expiry. Renewing extends your term; your harbormaster then assigns a new permit number."
            )}
          </p>
        </div>
        <div className="flex shrink-0 flex-col items-stretch gap-1 sm:items-end">
          <button
            type="button"
            onClick={() => void renew()}
            disabled={!view.renewableNow || renewing}
            className="min-h-11 rounded-lg bg-tideline-magenta px-4 py-2 text-xs font-semibold text-white transition-colors hover:bg-tideline-magenta-hover focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta disabled:cursor-not-allowed disabled:opacity-40 sm:min-h-10 motion-reduce:transition-none"
          >
            {renewing ? "Renewing…" : "Renew"}
          </button>
          {!view.renewableNow && (
            <span className="text-xs text-tideline-slate">
              {view.periodEnd ? "Renewal window closed" : "Renewal opens near expiry"}
            </span>
          )}
        </div>
      </div>
    </section>
  );
}

// LocationMap is the small locator on a permit page: the harbor (its boundaries, mooring fields,
// restricted areas and moorings) with the record's location as a fixed pin. It cannot be moved
// or clicked (HarborMap size "thumb"). MapLibre rendering is the jsdom carve-out (convention #17).
export function LocationMap({
  lng,
  lat,
  brand,
  data,
}: {
  lng: number;
  lat: number;
  brand: string;
  data: MapData | null;
}) {
  return (
    <HarborMap
      size="thumb"
      data={data}
      brand={brand}
      focus={{ lng, lat }}
      pin={{ lng, lat, draggable: false }}
      label="Location map"
    />
  );
}
