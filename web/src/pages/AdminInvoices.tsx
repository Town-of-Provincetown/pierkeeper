import { useCallback, useEffect, useState, type FormEvent, type ReactNode } from "react";
import type { components } from "@harbor/core";
import { api } from "../auth/csrf";
import { useFlash } from "../flash/FlashProvider";
import { apiCall, serverMessage } from "../lib/apiCall";
import { dollarsToCents, formatMoment, money } from "../lib/format";
import { useIndexUrlState, type IndexUrlConfig } from "../lib/indexUrlState";
import { localDirectory, type LocalDirectorySpec } from "../lib/localDirectory";
import { Button } from "../ui/Button";
import { GLCodeSelect } from "../ui/GLCodeSelect";
import { IndexPage, type IndexPageView } from "../ui/IndexPage";
import type { SortableTableColumn } from "../ui/SortableTable";
import { InvoiceRow } from "../invoice/InvoiceRow";
import { InvoiceStatusBadge } from "../invoice/InvoiceStatusBadge";
import { SendOpenInvoicesPanel } from "../invoice/SendInvoice";
import { BillAccountsPanel } from "../sales/BillAccountsPanel";
import { PersonLink, ROW_ACTION, RowPanel } from "./paymentsParts";

type Invoice = components["schemas"]["Invoice"];
type GLCode = components["schemas"]["GLCode"];
type PickerUser = components["schemas"]["PickerUser"];

type DraftLine = { description: string; amountDollars: string; glCodeId: string | null };

type InvoiceView = "all" | Invoice["status"];
type InvoiceSort = "reference" | "customer" | "status" | "issued" | "paid" | "total" | "balance";

const VIEWS: readonly IndexPageView<InvoiceView>[] = [
  { key: "all", label: "All" },
  { key: "open", label: "Open" },
  { key: "paid", label: "Paid" },
  { key: "void", label: "Void" },
  { key: "refunded", label: "Refunded" },
];

const URL_CONFIG: IndexUrlConfig<InvoiceView, InvoiceSort, never> = {
  views: VIEWS.map((v) => v.key),
  sorts: {
    issued: { defaultDir: "desc" },
    reference: {},
    customer: {},
    status: {},
    paid: { defaultDir: "desc" },
    total: { defaultDir: "desc" },
    balance: { defaultDir: "desc" },
  },
  defaultSort: "issued",
};

const holderOf = (inv: Invoice) => inv.holderName || inv.holderEmail || "";

const DIRECTORY: LocalDirectorySpec<Invoice, InvoiceView, InvoiceSort, never> = {
  views: {
    all: () => true,
    open: (inv) => inv.status === "open",
    paid: (inv) => inv.status === "paid",
    void: (inv) => inv.status === "void",
    refunded: (inv) => inv.status === "refunded",
  },
  searchText: (inv) => [inv.reference, inv.holderName, inv.holderEmail, inv.memo],
  sorts: {
    issued: (inv) => inv.issuedAt,
    reference: (inv) => inv.reference,
    customer: holderOf,
    status: (inv) => inv.status,
    paid: (inv) => inv.paidAt,
    total: (inv) => inv.totalCents,
    balance: (inv) => inv.balanceCents,
  },
};

const HEADER_BUTTON =
  "inline-flex min-h-11 items-center justify-center rounded-lg border border-tideline-line bg-tideline-paper px-3.5 py-2 text-sm font-medium text-tideline-abyss transition-colors hover:bg-tideline-fog focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta";

type Panel = "new" | "send" | "bill" | { invoiceId: string };

// InvoicesView is the invoice list of the Payments tab (a List Page). One panel at a time opens
// above the list: the actions of one invoice, the manual "New invoice" form (customer, memo and
// GL-coded lines), "Bill account purchases" or "Email open invoices".
export function InvoicesView({ brand, listSwitch }: { brand: string; listSwitch?: ReactNode }) {
  const flash = useFlash();
  const url = useIndexUrlState(URL_CONFIG);
  const [invoices, setInvoices] = useState<Invoice[]>([]);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [panel, setPanel] = useState<Panel | null>(null);
  const [codes, setCodes] = useState<GLCode[]>([]);
  const [users, setUsers] = useState<PickerUser[]>([]);
  // Email the new invoice now (default), or create it and send it later.
  const [sendNow, setSendNow] = useState(true);
  const [note, setNote] = useState("");

  // New-invoice draft.
  const [holderId, setHolderId] = useState("");
  const [memo, setMemo] = useState("");
  const [lines, setLines] = useState<DraftLine[]>([{ description: "", amountDollars: "", glCodeId: null }]);

  const load = useCallback(async () => {
    setLoadError(null);
    const { data, error } = await api.GET("/admin/invoices", { params: { query: {} } });
    setLoading(false);
    if (!data) {
      setLoadError(serverMessage(error) ?? "Could not load the invoices.");
      return;
    }
    setInvoices(data);
  }, []);
  useEffect(() => {
    void load();
  }, [load]);
  useEffect(() => {
    void api.GET("/admin/gl-codes").then(({ data }) => setCodes(data ?? []));
    void api.GET("/admin/harbor/users").then(({ data }) => setUsers(data ?? []));
  }, []);

  const createGLCode = useCallback(
    async (code: string): Promise<GLCode | null> => {
      const { data, response } = await api.POST("/admin/gl-codes", { body: { code } });
      if (!response.ok || !data) {
        flash.error("Couldn't create that GL code.");
        return null;
      }
      setCodes((prev) => (prev.some((c) => c.id === data.id) ? prev : [...prev, data].sort((a, b) => a.code.localeCompare(b.code))));
      return data;
    },
    [flash],
  );

  async function createInvoice(e: FormEvent) {
    e.preventDefault();
    if (!holderId) {
      flash.error("Pick the customer to invoice.");
      return;
    }
    const bodyLines: { description: string; amountCents: number; glCodeId: string }[] = [];
    for (const l of lines) {
      const cents = dollarsToCents(l.amountDollars || "0");
      if (!l.description.trim() || Number.isNaN(cents) || cents <= 0 || !l.glCodeId) {
        flash.error("Every line needs a description, an amount above $0, and a GL code.");
        return;
      }
      bodyLines.push({ description: l.description.trim(), amountCents: cents, glCodeId: l.glCodeId });
    }
    await apiCall(
      () => api.POST("/admin/invoices", {
          body: { holderUserId: holderId, memo: memo.trim() || undefined, lines: bodyLines, sendEmail: sendNow, note: sendNow && note.trim() ? note.trim() : undefined },
        }),
      {
        flash,
        success: sendNow ? "Invoice created and emailed." : "Invoice created. Email it when you are ready.",
        // A 400 carries the server's reason, e.g. which line has an inactive GL code.
        onSuccess: () => {
          setPanel(null);
          setHolderId("");
          setMemo("");
          setNote("");
          setLines([{ description: "", amountDollars: "", glCodeId: null }]);
          void load();
        },
      },
    );
  }

  const directory = localDirectory(invoices, url.state, DIRECTORY);
  const managed = typeof panel === "object" && panel ? invoices.find((i) => i.id === panel.invoiceId) : undefined;
  const toggle = (next: "send" | "bill") => setPanel((cur) => (cur === next ? null : next));

  const columns: SortableTableColumn<Invoice>[] = [
    {
      key: "reference",
      label: "Invoice",
      sortable: true,
      locked: true,
      render: (inv) => <span className="tideline-mono font-medium">{inv.reference}</span>,
    },
    {
      key: "customer",
      label: "Customer",
      sortable: true,
      render: (inv) => <PersonLink id={inv.holderUserId} name={holderOf(inv)} />,
    },
    { key: "email", label: "Email", defaultVisible: false, render: (inv) => inv.holderEmail || "—" },
    { key: "status", label: "Status", sortable: true, render: (inv) => <InvoiceStatusBadge status={inv.status} /> },
    { key: "issued", label: "Issued", sortable: true, tabular: true, render: (inv) => formatMoment(inv.issuedAt) },
    { key: "paid", label: "Paid", sortable: true, tabular: true, defaultVisible: false, render: (inv) => formatMoment(inv.paidAt) || "—" },
    { key: "total", label: "Total", sortable: true, tabular: true, align: "right", render: (inv) => money(inv.totalCents) },
    {
      key: "balance",
      label: "Balance due",
      sortable: true,
      tabular: true,
      align: "right",
      render: (inv) => (inv.balanceCents > 0 ? <span className="font-semibold text-tideline-magenta">{money(inv.balanceCents)}</span> : "—"),
    },
    { key: "memo", label: "Memo", render: (inv) => inv.memo || "—" },
    {
      key: "actions",
      label: "Actions",
      render: (inv) => (
        <button type="button" className={ROW_ACTION} aria-label={`Manage invoice ${inv.reference}`} onClick={() => setPanel({ invoiceId: inv.id })}>
          Manage
        </button>
      ),
    },
  ];

  const newInvoiceForm = (
      <form onSubmit={createInvoice} className="space-y-3 rounded-xl border border-tideline-line bg-tideline-paper p-4" aria-label="New invoice">
        <div className="grid gap-3 sm:grid-cols-2">
          <label className="block text-sm">
            <span className="block text-slate-600 mb-1">Customer</span>
            <select
              className="w-full rounded-sm border border-slate-300 px-2 py-1.5"
              value={holderId}
              onChange={(e) => setHolderId(e.target.value)}
              aria-label="Customer to invoice"
            >
              <option value="">— pick a customer —</option>
              {users.map((u) => (
                <option key={u.id} value={u.id}>
                  {u.displayName ? `${u.displayName} (${u.email})` : u.email}
                </option>
              ))}
            </select>
          </label>
          <label className="block text-sm">
            <span className="block text-slate-600 mb-1">Memo (optional)</span>
            <input
              className="w-full rounded-sm border border-slate-300 px-2 py-1.5"
              value={memo}
              onChange={(e) => setMemo(e.target.value)}
              placeholder="Dock repair"
            />
          </label>
        </div>
        {lines.map((l, i) => (
          <div key={i} className="grid items-start gap-2 sm:grid-cols-[1fr_7rem_14rem_auto]">
            <input
              className="rounded-sm border border-slate-300 px-2 py-1.5 text-sm"
              placeholder="Line description"
              aria-label={`Line ${i + 1} description`}
              value={l.description}
              onChange={(e) => setLines((prev) => prev.map((x, j) => (j === i ? { ...x, description: e.target.value } : x)))}
            />
            <input
              className="rounded-sm border border-slate-300 px-2 py-1.5 text-sm"
              placeholder="$"
              inputMode="decimal"
              aria-label={`Line ${i + 1} amount`}
              value={l.amountDollars}
              onChange={(e) => setLines((prev) => prev.map((x, j) => (j === i ? { ...x, amountDollars: e.target.value } : x)))}
            />
            <GLCodeSelect
              id={`inv-line-${i}-gl`}
              codes={codes}
              value={l.glCodeId}
              onChange={(id) => setLines((prev) => prev.map((x, j) => (j === i ? { ...x, glCodeId: id } : x)))}
              onCreate={createGLCode}
            />
            <button
              type="button"
              className="text-slate-400 hover:text-red-600 text-sm py-1.5"
              aria-label={`Remove line ${i + 1}`}
              onClick={() => setLines((prev) => (prev.length > 1 ? prev.filter((_, j) => j !== i) : prev))}
            >
              ✕
            </button>
          </div>
        ))}
        {sendNow && (
          <label className="block text-sm">
            <span className="block text-slate-600 mb-1">Note in the email (optional)</span>
            <textarea
              className="w-full rounded-sm border border-slate-300 px-2 py-1.5"
              rows={2}
              maxLength={2000}
              value={note}
              onChange={(e) => setNote(e.target.value)}
            />
          </label>
        )}
        <div className="flex flex-wrap items-center gap-3">
          <button
            type="button"
            className="text-sm underline"
            style={{ color: brand }}
            onClick={() => setLines((prev) => [...prev, { description: "", amountDollars: "", glCodeId: null }])}
          >
            Add line
          </button>
          <label className="flex items-center gap-2 text-sm">
            <input type="checkbox" checked={sendNow} onChange={(e) => setSendNow(e.target.checked)} />
            <span>Email it to them now</span>
          </label>
          <button type="button" className="text-sm text-slate-500 underline" onClick={() => setPanel(null)}>
              Cancel
            </button>
            <Button type="submit">{sendNow ? "Create and email" : "Create invoice"}</Button>
        </div>
      </form>
  );

  return (
    <IndexPage<Invoice, InvoiceView>
      title="Invoices"
      pageTitle={false}
      className="min-h-0 p-0 sm:p-0"
      exportCsv={{
        path: "/admin/invoices/export",
        noun: { one: "invoice", many: "invoices" },
        matchingIds: directory.matches.map((inv) => inv.id),
      }}
      headerActions={
        <>
          {listSwitch}
          <button type="button" className={HEADER_BUTTON} aria-expanded={panel === "bill"} onClick={() => toggle("bill")}>
            Bill account purchases
          </button>
          <button type="button" className={HEADER_BUTTON} aria-expanded={panel === "send"} onClick={() => toggle("send")}>
            Email open invoices
          </button>
        </>
      }
      primaryAction={{ label: "New invoice", disabled: panel === "new", onClick: () => setPanel("new") }}
      aboveTable={
        panel === "new" ? (
          newInvoiceForm
        ) : panel === "bill" ? (
          <BillAccountsPanel onBilled={() => void load()} onClose={() => setPanel(null)} />
        ) : panel === "send" ? (
          <SendOpenInvoicesPanel
            openCount={invoices.filter((i) => i.status === "open" && i.balanceCents > 0).length}
            onSent={() => void load()}
            onClose={() => setPanel(null)}
          />
        ) : managed ? (
          <RowPanel label={`Invoice ${managed.reference}`} onClose={() => setPanel(null)}>
            <InvoiceRow key={managed.id} invoice={managed} onChange={load} tideline />
          </RowPanel>
        ) : undefined
      }
      items={directory.items}
      meta={directory.meta}
      columns={columns}
      getRowId={(inv) => inv.id}
      getRowLabel={(inv) => `Invoice ${inv.reference}`}
      getRowHref={(inv) => `/console/invoices/${inv.id}`}
      views={VIEWS}
      viewsLabel="Invoice statuses"
      onViewChange={(view) => url.setView(view)}
      searchValue={url.state.q}
      onSearchChange={(q) => url.setQuery(q)}
      searchLabel="Search invoices"
      searchPlaceholder="Search invoice number, customer, email or memo"
      onSortChange={(sort) => url.setSort(sort)}
      onPageChange={(page) => url.setPage(page)}
      loading={loading}
      error={loadError}
      onRetry={() => void load()}
      emptyMessage={invoices.length > 0 ? "No invoices match." : "No invoices."}
      storageKey="invoices"
    />
  );
}
