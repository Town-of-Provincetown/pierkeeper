import { useCallback, useEffect, useRef, useState } from "react";
import { Link, useLocation, useParams } from "react-router";
import type { components } from "@harbor/core";
import { usePageTitle } from "../usePageTitle";
import { api } from "../auth/csrf";
import { useBrand } from "../auth/ui";
import { money, paymentMethodLabel } from "../lib/format";
import { PageShell } from "../ui/PageShell";
import { ChargeStatusBadge } from "../pages/MyApplications";
import { Card } from "../ui/Card";
import { InvoiceStatusBadge } from "./InvoiceStatusBadge";
import { InvoiceAdminActions } from "./InvoiceAdminActions";
import { InvoicePayPanel } from "./InvoicePayPanel";
import { backLabel, fromState } from "../lib/checkoutReturn";
import { useAuth } from "../auth/AuthProvider";
import { isTownAdmin } from "../auth/permissions";
import { actionItemsChanged } from "../nav/useActionItems";

type Invoice = components["schemas"]["Invoice"];

// InvoicePage is THE page for one invoice, in two contexts; the URL decides which (convention #20):
//   personal (/invoices/:id)       — the holder's own invoice: pay online (card or bank, whole
//                                    or part) or read how to pay in person.
//   admin    (/admin/invoices/:id) — the same invoice with the harbormaster's actions (record a
//                                    payment, void, resend, refund) and no payment controls,
//                                    even on the admin's own invoice.
// In the personal view an admin who is not the holder sees a notice with a link to the admin
// view, never the invoice.
export default function InvoicePage({ mode }: { mode: "personal" | "admin" }) {
  const asAdmin = mode === "admin";
  usePageTitle("Invoice");
  const { id } = useParams<{ id: string }>();
  const activeInvoiceId = useRef(id);
  activeInvoiceId.current = id;
  const brand = useBrand();
  const [invoice, setInvoice] = useState<Invoice | null>(null);
  const [notFound, setNotFound] = useState(false);
  const [loaded, setLoaded] = useState(false);
  // The page the payer came from (the permit page, My permits), passed as link state.
  const location = useLocation();
  const from = fromState(location.state);
  const { me } = useAuth();
  const isAdminHere = isTownAdmin(me);
  const othersInvoice =
    !asAdmin && !!invoice && isAdminHere && !!invoice.holderEmail && invoice.holderEmail !== me?.email;

  useEffect(() => {
    if (!id) return;
    let active = true;
    setLoaded(false);
    setNotFound(false);
    void api.GET("/invoices/{id}", { params: { path: { id } } }).then(({ data, response }) => {
      if (!active) return;
      if (!response.ok || !data) {
        setNotFound(true);
      } else {
        setInvoice(data);
      }
      setLoaded(true);
    });
    return () => { active = false; };
  }, [id]);

  // A quiet reload: keeps the page on screen and shows the new payment and balance.
  const refresh = useCallback(async () => {
    if (!id) return;
    const { data, response } = await api.GET("/invoices/{id}", { params: { path: { id } } });
    if (activeInvoiceId.current === id && response.ok && data) {
      setInvoice(data);
      actionItemsChanged(); // a payment may have cleared "Pay $X" from the bell
    }
  }, [id]);

  const lines = (invoice?.charges ?? []).filter((c) => c.status !== "void" || invoice?.status === "void");

  return (
    <PageShell
      title={invoice ? `Invoice ${invoice.reference}` : "Invoice"}
      backLink={
        asAdmin
          ? undefined
          : from
            ? { to: from, label: backLabel(from) }
            : { to: "/applications", label: "Back to my permits & applications" }
      }
      breadcrumb={
        asAdmin
          ? {
              parent: { to: "/console/permits?tab=payments", label: "Payments" },
              current: invoice ? invoice.reference : "Invoice",
              loading: !loaded,
            }
          : undefined
      }
      maxWidth="max-w-2xl"
    >
      {!loaded ? (
        <p className="text-slate-400 text-sm">Loading…</p>
      ) : othersInvoice && invoice ? (
        <div className="rounded-xl border bg-white p-6 text-sm text-slate-600 space-y-2">
          <p>
            This invoice belongs to {invoice.holderName || invoice.holderEmail}. Your personal pages show only your
            own invoices.
          </p>
          <Link className="inline-block font-medium hover:underline" style={{ color: brand }} to={`/console/invoices/${invoice.id}`}>
            Open it in the admin view →
          </Link>
        </div>
      ) : notFound || !invoice ? (
        <div className="rounded-xl border bg-white p-6 text-sm text-slate-600 space-y-2">
          <p>We couldn't find that invoice — it may belong to another account.</p>
          {asAdmin ? (
            <Link className="underline" style={{ color: brand }} to="/console/permits?tab=payments">
              Payments
            </Link>
          ) : (
            <Link className="underline" style={{ color: brand }} to="/applications">
              My permits &amp; applications
            </Link>
          )}
        </div>
      ) : (
        <div className="rounded-xl border bg-white overflow-hidden">
          <div className="px-6 py-4 text-white" style={{ backgroundColor: brand }}>
            <div className="flex items-center justify-between">
              <div>
                <div className="text-lg font-semibold">Invoice {invoice.reference}</div>
                <div className="text-sm opacity-90">Issued {new Date(invoice.issuedAt).toLocaleDateString()}</div>
                {asAdmin && (
                  <div className="text-sm opacity-90">Billed to {invoice.holderName || invoice.holderEmail}</div>
                )}
              </div>
              <InvoiceStatusBadge status={invoice.status} />
            </div>
          </div>
          <div className="p-6 space-y-4">
            {invoice.memo && <p className="text-sm text-slate-600">{invoice.memo}</p>}
            <ul className="divide-y">
              {lines.map((c) => (
                <li key={c.id} className="py-2 flex items-center justify-between gap-3 text-sm">
                  <span className="text-slate-800">
                    {c.description}
                    {c.status === "paid" && c.method && (
                      <span className="block text-xs text-slate-500">Paid by {paymentMethodLabel(c.method, c.cardBrand, c.cardLast4)}</span>
                    )}
                  </span>
                  <span className="flex items-center gap-2">
                    <ChargeStatusBadge status={c.status} />
                    <span className="font-medium tabular-nums">{money(c.amountCents)}</span>
                  </span>
                </li>
              ))}
            </ul>
            <div className="flex items-center justify-between border-t pt-3 text-sm">
              <span className="font-semibold text-slate-800">Total</span>
              <span className="font-semibold tabular-nums">{money(invoice.totalCents)}</span>
            </div>
            {invoice.status === "void" ? (
              <p className="text-sm text-slate-500">This invoice was voided — nothing is due.</p>
            ) : asAdmin ? (
              invoice.balanceCents > 0 && (
                <div className="rounded-lg bg-amber-50 border border-amber-200 p-4 text-sm text-amber-900 space-y-1">
                  <p className="font-semibold">Balance due: {money(invoice.balanceCents)}</p>
                  <p>Record a payment or void the invoice with the harbormaster actions below.</p>
                </div>
              )
            ) : (
              // The one payment panel: whole or part, card or bank, in place.
              <InvoicePayPanel invoiceId={invoice.id} invoice={invoice} returnTo={from ?? `/invoices/${invoice.id}`} onChanged={refresh} />
            )}
            {invoice.status !== "void" && invoice.balanceCents === 0 && (
              <p className="rounded-lg bg-green-50 border border-green-200 p-4 text-sm text-green-800">
                Settled{invoice.paidAt ? ` on ${new Date(invoice.paidAt).toLocaleDateString()}` : ""} — no payment is due.
              </p>
            )}
          </div>
        </div>
      )}
      {asAdmin && invoice && !othersInvoice && (
        <Card className="mt-5 p-4">
          <h2 className="mb-2 text-sm font-semibold text-slate-500">Harbormaster actions</h2>
          <InvoiceAdminActions invoice={invoice} onChange={refresh} />
        </Card>
      )}
    </PageShell>
  );
}
