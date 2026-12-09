import { useEffect, useState, type ReactNode } from "react";
import { Link, useSearchParams } from "react-router";
import { usePageTitle } from "../usePageTitle";
import { api } from "../auth/csrf";
import { useBrand } from "../auth/ui";
import { useFlash } from "../flash/FlashProvider";
import { serverMessage } from "../lib/apiCall";
import { PageShell } from "../ui/PageShell";
import { Card } from "../ui/Card";
import { Tabs } from "../ui/Tabs";
import { formatDay, formatMoment, money, paymentMethodLabel } from "../lib/format";
import {
  RANGE_PRESETS, earnedCsv, isoDay, owedCsv, presetRange,
  type DateRange, type EarnedReport, type OwedReport, type ReportLine,
} from "../lib/accounting";

type Tab = "earned" | "owed";

// The viewer's time zone sets the day boundaries, so "March" means March where the
// harbormaster is, not in UTC.
const viewerZone = () => {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC";
  } catch {
    return "UTC";
  }
};

function download(name: string, csv: string) {
  const url = URL.createObjectURL(new Blob([csv], { type: "text/csv;charset=utf-8" }));
  const a = document.createElement("a");
  a.href = url;
  a.download = name;
  document.body.appendChild(a);
  a.click();
  a.remove();
  URL.revokeObjectURL(url);
}

export default function AdminAccounting() {
  usePageTitle("Accounting");
  const brand = useBrand();
  const [params, setParams] = useSearchParams();
  const tab: Tab = params.get("tab") === "owed" ? "owed" : "earned";
  return (
    <PageShell title="Accounting" subtitle="Reports of Revenue and Accounts receivable for the municipality." maxWidth="max-w-5xl">
      <Tabs<Tab>
        label="Reports"
        brand={brand}
        value={tab}
        onChange={(k) => setParams({ tab: k }, { replace: true })}
        tabs={[
          { key: "earned", label: "Revenue" },
          { key: "owed", label: "Accounts receivable" },
        ]}
      />
      <div className="mt-4">{tab === "earned" ? <EarnedPanel /> : <OwedPanel />}</div>
    </PageShell>
  );
}

function Figure({ label, value, sub, tone }: { label: string; value: string; sub?: string; tone?: "good" | "warn" }) {
  const color = tone === "good" ? "text-emerald-700" : tone === "warn" ? "text-amber-700" : "text-slate-800";
  return (
    <div className="rounded-lg border border-slate-200 bg-white px-4 py-3">
      <div className="text-xs font-medium uppercase tracking-wide text-slate-500">{label}</div>
      <div className={`mt-1 text-xl font-semibold tabular-nums ${color}`}>{value}</div>
      {sub && <div className="mt-0.5 text-xs text-slate-500">{sub}</div>}
    </div>
  );
}

function Table({ caption, head, children }: { caption: string; head: ReactNode[]; children: ReactNode }) {
  return (
    <Card>
      <div className="overflow-x-auto">
        <table className="w-full text-sm">
          <caption className="px-4 pt-3 pb-1 text-left font-semibold text-slate-700">{caption}</caption>
          <thead>
            <tr className="border-b border-slate-200 text-left text-xs uppercase tracking-wide text-slate-500">
              {head.map((h, i) => (
                <th key={i} scope="col" className={`px-4 py-2 font-medium ${i > 0 && typeof h === "string" && /Collected|Refunded|Net|Owed|Amount|Lines|Days/.test(h) ? "text-right" : ""}`}>
                  {h}
                </th>
              ))}
            </tr>
          </thead>
          <tbody className="divide-y divide-slate-100">{children}</tbody>
        </table>
      </div>
    </Card>
  );
}

const num = "px-4 py-2 text-right tabular-nums";
const cell = "px-4 py-2";

function GLName({ code, description }: { code: string; description: string }) {
  return (
    <>
      <span className="font-mono text-slate-800">{code || "—"}</span>
      {description && <span className="ml-2 text-slate-500">{description}</span>}
    </>
  );
}

function InvoiceLink({ l }: { l: ReportLine }) {
  if (!l.invoiceId) return <span className="text-slate-400">—</span>;
  return <Link className="underline" to={`/console/invoices/${l.invoiceId}`}>{l.invoiceReference}</Link>;
}

function EarnedPanel() {
  const flash = useFlash();
  const [range, setRange] = useState<DateRange>(() => presetRange("this_month"));
  const [report, setReport] = useState<EarnedReport | null>(null);
  const [loading, setLoading] = useState(false);

  useEffect(() => {
    if (!range.from || !range.to) return;
    let live = true;
    setLoading(true);
    void api
      .GET("/admin/accounting/earned", { params: { query: { from: range.from, to: range.to, tz: viewerZone() } } })
      .then(({ data, error }) => {
        if (!live) return;
        setLoading(false);
        if (error || !data) {
          flash.error(serverMessage(error) ?? "Couldn't load the report. Please try again.");
          return;
        }
        setReport(data);
      });
    return () => {
      live = false;
    };
    // flash is stable for the page's life
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [range.from, range.to]);

  const lines = report
    ? [
        ...report.collected.map((l) => ({ l, refund: false })),
        ...report.refunded.map((l) => ({ l, refund: true })),
      ].sort((a, b) => b.l.at.localeCompare(a.l.at))
    : [];

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-end gap-3">
        <div className="flex flex-wrap gap-1" role="group" aria-label="Date range">
          {RANGE_PRESETS.map((p) => {
            const r = presetRange(p.key);
            const on = r.from === range.from && r.to === range.to;
            return (
              <button
                key={p.key}
                type="button"
                aria-pressed={on}
                onClick={() => setRange(r)}
                className={`rounded-full border px-3 py-1 text-sm ${on ? "border-slate-800 bg-slate-800 text-white" : "border-slate-300 text-slate-700 hover:bg-slate-50"}`}
              >
                {p.label}
              </button>
            );
          })}
        </div>
        <label className="text-sm text-slate-600">
          From
          <input type="date" className="ml-2 rounded-sm border border-slate-300 px-2 py-1" value={range.from} max={range.to}
            onChange={(e) => setRange({ ...range, from: e.target.value })} />
        </label>
        <label className="text-sm text-slate-600">
          To
          <input type="date" className="ml-2 rounded-sm border border-slate-300 px-2 py-1" value={range.to} min={range.from}
            onChange={(e) => setRange({ ...range, to: e.target.value })} />
        </label>
        <button
          type="button"
          disabled={!report}
          onClick={() => report && download(`earned-${report.from}-to-${report.to}.csv`, earnedCsv(report))}
          className="ml-auto rounded-sm border border-slate-300 px-3 py-1.5 text-sm text-slate-700 hover:bg-slate-50 disabled:opacity-50"
        >
          Download CSV
        </button>
      </div>

      {!report ? (
        <p className="text-sm text-slate-400">Loading…</p>
      ) : (
        <div className={`space-y-4 ${loading ? "opacity-60" : ""}`}>
          <p className="text-sm text-slate-500">
            {formatDay(report.from)} – {formatDay(report.to)}. A payment counts on the day it was paid. A refund counts on
            the day it was refunded.
          </p>
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
            <Figure label="Collected" value={money(report.collectedCents)}
              sub={report.clearingCents > 0 ? `${money(report.clearingCents)} of it is a bank payment still clearing` : undefined} />
            <Figure label="Refunded" value={money(report.refundedCents)} />
            <Figure label="Net earned" value={money(report.netCents)} tone="good" />
          </div>

          {lines.length === 0 ? (
            <Card><p className="px-4 py-6 text-sm text-slate-500">No payments or refunds in this period.</p></Card>
          ) : (
            <>
              <Table caption="By GL code" head={["GL code", "Collected", "Refunded", "Net"]}>
                {report.byGlCode.map((g) => (
                  <tr key={g.glCode}>
                    <td className={cell}><GLName code={g.glCode} description={g.description} /></td>
                    <td className={num}>{money(g.collectedCents)}</td>
                    <td className={num}>{g.refundedCents ? `−${money(g.refundedCents)}` : money(0)}</td>
                    <td className={`${num} font-medium`}>{money(g.netCents)}</td>
                  </tr>
                ))}
                <tr className="bg-slate-50 font-semibold">
                  <td className={cell}>Total</td>
                  <td className={num}>{money(report.collectedCents)}</td>
                  <td className={num}>{report.refundedCents ? `−${money(report.refundedCents)}` : money(0)}</td>
                  <td className={num}>{money(report.netCents)}</td>
                </tr>
              </Table>

              <Table caption="By payment method" head={["Method", "Collected", "Refunded", "Net"]}>
                {report.byMethod.map((m) => (
                  <tr key={m.method}>
                    <td className={`${cell} capitalize`}>{paymentMethodLabel(m.method) || "—"}</td>
                    <td className={num}>{money(m.collectedCents)}</td>
                    <td className={num}>{m.refundedCents ? `−${money(m.refundedCents)}` : money(0)}</td>
                    <td className={`${num} font-medium`}>{money(m.netCents)}</td>
                  </tr>
                ))}
              </Table>

              <Table caption={`Every payment and refund (${lines.length})`} head={["Date", "Person", "Description", "GL code", "Invoice", "Method", "Amount"]}>
                {lines.map(({ l, refund }) => (
                  <tr key={`${refund ? "r" : "p"}-${l.chargeId}`}>
                    <td className={`${cell} whitespace-nowrap`}>{formatMoment(l.at)}</td>
                    <td className={cell}>
                      <Link className="underline" to={`/console/users/${l.holderUserId}`}>{l.holderName || l.holderEmail}</Link>
                    </td>
                    <td className={cell}>
                      {l.description}
                      {refund && <span className="ml-2 rounded-sm bg-rose-100 px-1.5 py-0.5 text-xs text-rose-800">Refund</span>}
                      {l.clearing && <span className="ml-2 rounded-sm bg-amber-100 px-1.5 py-0.5 text-xs text-amber-800">Clearing</span>}
                    </td>
                    <td className={`${cell} font-mono`}>{l.glCode}</td>
                    <td className={cell}><InvoiceLink l={l} /></td>
                    <td className={`${cell} capitalize`}>{paymentMethodLabel(l.method)}</td>
                    <td className={`${num} ${refund ? "text-rose-700" : ""}`}>{refund ? `−${money(l.amountCents)}` : money(l.amountCents)}</td>
                  </tr>
                ))}
              </Table>
            </>
          )}
        </div>
      )}
    </div>
  );
}

function OwedPanel() {
  const flash = useFlash();
  const [report, setReport] = useState<OwedReport | null>(null);

  useEffect(() => {
    void api.GET("/admin/accounting/owed").then(({ data, error }) => {
      if (error || !data) {
        flash.error(serverMessage(error) ?? "Couldn't load the report. Please try again.");
        return;
      }
      setReport(data);
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  if (!report) return <p className="text-sm text-slate-400">Loading…</p>;
  const a = report.aging;
  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center gap-3">
        <p className="text-sm text-slate-500">
          As of {formatMoment(report.asOf)}. Age counts from the day the invoice was issued.
        </p>
        <button
          type="button"
          onClick={() => download(`owed-${isoDay(new Date(report.asOf))}.csv`, owedCsv(report))}
          className="ml-auto rounded-sm border border-slate-300 px-3 py-1.5 text-sm text-slate-700 hover:bg-slate-50"
        >
          Download CSV
        </button>
      </div>

      <div className="grid grid-cols-2 gap-3 sm:grid-cols-5">
        <div className="col-span-2 sm:col-span-1">
          <Figure label="Total owed" value={money(report.totalCents)} tone={report.totalCents > 0 ? "warn" : undefined} />
        </div>
        <Figure label="0–30 days" value={money(a.currentCents)} />
        <Figure label="31–60 days" value={money(a.days31To60Cents)} />
        <Figure label="61–90 days" value={money(a.days61To90Cents)} />
        <Figure label="Over 90 days" value={money(a.over90Cents)} tone={a.over90Cents > 0 ? "warn" : undefined} />
      </div>

      {report.lines.length === 0 ? (
        <Card><p className="px-4 py-6 text-sm text-slate-500">Nobody owes the municipality money.</p></Card>
      ) : (
        <>
          <Table caption="By GL code" head={["GL code", "Owed"]}>
            {report.byGlCode.map((g) => (
              <tr key={g.glCode}>
                <td className={cell}><GLName code={g.glCode} description={g.description} /></td>
                <td className={`${num} font-medium`}>{money(g.owedCents)}</td>
              </tr>
            ))}
          </Table>

          <Table caption={`By person (${report.byHolder.length})`} head={["Person", "Oldest", "Lines", "Owed"]}>
            {report.byHolder.map((h) => (
              <tr key={h.holderUserId}>
                <td className={cell}>
                  <Link className="underline" to={`/console/users/${h.holderUserId}`}>{h.name || h.email}</Link>
                  {h.name && <div className="text-xs text-slate-500">{h.email}</div>}
                </td>
                <td className={cell}>{formatMoment(h.oldestAt)}</td>
                <td className={num}>{h.lines}</td>
                <td className={`${num} font-medium`}>{money(h.owedCents)}</td>
              </tr>
            ))}
          </Table>

          <Table caption={`Every owed line (${report.lines.length})`} head={["Issued", "Days", "Person", "Description", "GL code", "Invoice", "Amount"]}>
            {report.lines.map((l) => (
              <tr key={l.chargeId}>
                <td className={`${cell} whitespace-nowrap`}>{formatMoment(l.at)}</td>
                <td className={`${num} ${l.ageDays > 90 ? "text-amber-700 font-medium" : ""}`}>{l.ageDays}</td>
                <td className={cell}>
                  <Link className="underline" to={`/console/users/${l.holderUserId}`}>{l.holderName || l.holderEmail}</Link>
                </td>
                <td className={cell}>{l.description}</td>
                <td className={`${cell} font-mono`}>{l.glCode}</td>
                <td className={cell}><InvoiceLink l={l} /></td>
                <td className={num}>{money(l.amountCents)}</td>
              </tr>
            ))}
          </Table>
        </>
      )}
    </div>
  );
}
