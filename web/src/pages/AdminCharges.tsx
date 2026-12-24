import { useCallback, useEffect, useState, type ReactNode } from "react";
import { Link } from "react-router";
import type { components } from "@harbor/core";
import { api } from "../auth/csrf";
import { serverMessage } from "../lib/apiCall";
import { formatMoment, money, paymentMethodLabel } from "../lib/format";
import { useIndexUrlState, type IndexUrlConfig } from "../lib/indexUrlState";
import { localDirectory, type LocalDirectorySpec } from "../lib/localDirectory";
import { FilterSelect } from "../ui/FilterSelect";
import { IndexPage, type IndexPageView } from "../ui/IndexPage";
import type { SortableTableColumn } from "../ui/SortableTable";
import { ChargeStatusBadge } from "./MyApplications";
import { PersonLink, ROW_ACTION, RowPanel } from "./paymentsParts";

type Charge = components["schemas"]["Charge"];
type ChargeView = "all" | Charge["status"];
type ChargeSort = "description" | "customer" | "kind" | "glCode" | "status" | "amount" | "created" | "paid";

const KIND_LABELS: Record<Charge["kind"], string> = {
  permit_fee: "Permit fee",
  waitlist_fee: "Waitlist fee",
  convenience_fee: "Convenience fee",
  manual: "Manual",
  product: "Product",
};
const KINDS = Object.keys(KIND_LABELS) as Charge["kind"][];

const VIEWS: readonly IndexPageView<ChargeView>[] = [
  { key: "all", label: "All" },
  { key: "owed", label: "Owed" },
  { key: "paid", label: "Paid" },
  { key: "void", label: "Void" },
  { key: "refunded", label: "Refunded" },
];

const URL_CONFIG: IndexUrlConfig<ChargeView, ChargeSort, "kind"> = {
  views: VIEWS.map((v) => v.key),
  sorts: {
    created: { defaultDir: "desc" },
    description: {},
    customer: {},
    kind: {},
    glCode: {},
    status: {},
    amount: { defaultDir: "desc" },
    paid: { defaultDir: "desc" },
  },
  defaultSort: "created",
  filters: { kind: { values: KINDS } },
};

const holderOf = (c: Charge) => c.holderName || c.holderEmail || "";

const DIRECTORY: LocalDirectorySpec<Charge, ChargeView, ChargeSort, "kind"> = {
  views: {
    all: () => true,
    owed: (c) => c.status === "owed",
    paid: (c) => c.status === "paid",
    void: (c) => c.status === "void",
    refunded: (c) => c.status === "refunded",
  },
  filters: { kind: (c, value) => c.kind === value },
  searchText: (c) => [c.description, c.holderName, c.holderEmail, c.glCode, c.reference],
  sorts: {
    created: (c) => c.createdAt,
    description: (c) => c.description,
    customer: holderOf,
    kind: (c) => KIND_LABELS[c.kind],
    glCode: (c) => c.glCode,
    status: (c) => c.status,
    amount: (c) => c.amountCents,
    paid: (c) => c.paidAt,
  },
};

// ChargesView is the charge list of the Payments tab (a List Page). The panel above the list
// holds the actions of one charge: record a payment, or void it.
export function ChargesView({ brand, listSwitch }: { brand: string; listSwitch?: ReactNode }) {
  const url = useIndexUrlState(URL_CONFIG);
  const [charges, setCharges] = useState<Charge[]>([]);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [managing, setManaging] = useState<string | null>(null);

  const load = useCallback(async () => {
    setLoadError(null);
    const { data, error } = await api.GET("/admin/charges", { params: { query: {} } });
    setLoading(false);
    if (!data) {
      setLoadError(serverMessage(error) ?? "Could not load the charges.");
      return;
    }
    setCharges(data);
  }, []);
  useEffect(() => {
    void load();
  }, [load]);

  const directory = localDirectory(charges, url.state, DIRECTORY);
  const managed = charges.find((c) => c.id === managing);
  const kind = typeof url.state.filters.kind === "string" ? url.state.filters.kind : "";

  const columns: SortableTableColumn<Charge>[] = [
    { key: "description", label: "Charge", sortable: true, locked: true, render: (c) => c.description },
    { key: "customer", label: "Customer", sortable: true, render: (c) => <PersonLink id={c.holderUserId} name={holderOf(c)} /> },
    { key: "email", label: "Email", defaultVisible: false, render: (c) => c.holderEmail || "—" },
    { key: "kind", label: "Kind", sortable: true, render: (c) => KIND_LABELS[c.kind] },
    { key: "glCode", label: "GL code", sortable: true, render: (c) => <span className="tideline-mono">{c.glCode || "—"}</span> },
    { key: "status", label: "Status", sortable: true, render: (c) => <ChargeStatusBadge status={c.status} /> },
    { key: "amount", label: "Amount", sortable: true, tabular: true, align: "right", render: (c) => money(c.amountCents) },
    { key: "created", label: "Created", sortable: true, tabular: true, render: (c) => formatMoment(c.createdAt) },
    { key: "paid", label: "Paid", sortable: true, tabular: true, defaultVisible: false, render: (c) => formatMoment(c.paidAt) || "—" },
    {
      key: "method",
      label: "Method",
      defaultVisible: false,
      render: (c) => (c.status === "paid" ? paymentMethodLabel(c.method, c.cardBrand, c.cardLast4) : "—"),
    },
    { key: "paymentReference", label: "Payment reference", defaultVisible: false, render: (c) => c.reference || "—" },
    {
      key: "actions",
      label: "Actions",
      render: (c) => (
        <button type="button" className={ROW_ACTION} aria-label={`Manage ${c.description}`} onClick={() => setManaging(c.id)}>
          {c.status === "owed" ? "Manage" : "Details"}
        </button>
      ),
    },
  ];

  return (
    <IndexPage<Charge, ChargeView>
      title="Charges"
      pageTitle={false}
      className="min-h-0 p-0 sm:p-0"
      exportCsv={{
        path: "/admin/charges/export",
        noun: { one: "charge", many: "charges" },
        matchingIds: directory.matches.map((c) => c.id),
      }}
      headerActions={listSwitch}
      aboveTable={
        managed ? (
          <RowPanel label={`Charge ${managed.description}`} onClose={() => setManaging(null)}>
            <ChargeRow key={managed.id} charge={managed} brand={brand} onChange={load} />
          </RowPanel>
        ) : undefined
      }
      items={directory.items}
      meta={directory.meta}
      columns={columns}
      getRowId={(c) => c.id}
      getRowLabel={(c) => c.description}
      onRowOpen={(c) => setManaging(c.id)}
      views={VIEWS}
      viewsLabel="Charge statuses"
      onViewChange={(view) => url.setView(view)}
      searchValue={url.state.q}
      onSearchChange={(q) => url.setQuery(q)}
      searchLabel="Search charges"
      searchPlaceholder="Search charge, customer, email or GL code"
      filters={
        <FilterSelect
          label="Filter by kind"
          allLabel="All kinds"
          value={kind}
          onChange={(value) => url.setFilter("kind", value)}
          options={KINDS.map((value) => ({ value, label: KIND_LABELS[value] }))}
        />
      }
      onSortChange={(sort) => url.setSort(sort)}
      onPageChange={(page) => url.setPage(page)}
      loading={loading}
      error={loadError}
      onRetry={() => void load()}
      emptyMessage={charges.length > 0 ? "No charges match." : "No charges."}
      storageKey="charges"
    />
  );
}

function ChargeRow({ charge, brand, onChange }: { charge: Charge; brand: string; onChange: () => Promise<void> }) {
  const [method, setMethod] = useState<"cash" | "check" | "other">("cash");
  const [reference, setReference] = useState("");
  const [busy, setBusy] = useState(false);
  const [msg, setMsg] = useState("");

  async function record() {
    setBusy(true);
    setMsg("");
    const { response } = await api.POST("/admin/charges/{id}/record-payment", {
      params: { path: { id: charge.id } },
      body: { method, reference: reference || undefined },
    });
    setBusy(false);
    if (response.status === 204) await onChange();
    else setMsg("Could not record payment.");
  }

  async function voidCharge() {
    setBusy(true);
    setMsg("");
    const { response } = await api.POST("/admin/charges/{id}/void", { params: { path: { id: charge.id } } });
    setBusy(false);
    if (response.status === 204) await onChange();
    else setMsg("Could not void charge.");
  }

  return (
    <li className="rounded-xl border bg-white px-4 py-3">
      <div className="flex items-center justify-between gap-3">
        <div>
          <div className="font-medium text-slate-800">
            {charge.description} <span className="text-slate-500">· {money(charge.amountCents)}</span>
          </div>
          <div className="text-xs text-slate-400">
            {/* Whose charge this is, linked to that person's page. */}
            {charge.holderUserId && (
              <>
                <Link to={`/console/users/${charge.holderUserId}`} className="font-medium text-slate-600 hover:underline">
                  {charge.holderName || charge.holderEmail}
                </Link>
                {" · "}
              </>
            )}
            {KIND_LABELS[charge.kind]} · GL {charge.glCode}
          </div>
          {charge.status === "paid" && (
            <div className="text-xs text-slate-500 mt-0.5">
              Paid by {paymentMethodLabel(charge.method, charge.cardBrand, charge.cardLast4)}{charge.reference ? ` · ${charge.reference}` : ""}
              {charge.paidAt ? ` · ${new Date(charge.paidAt).toLocaleDateString()}` : ""}
            </div>
          )}
        </div>
        <ChargeStatusBadge status={charge.status} />
      </div>

      {charge.status === "owed" && (
        <div className="mt-3 flex flex-wrap items-end gap-2 border-t pt-3">
          <label className="block">
            <span className="block text-xs text-slate-500 mb-1">Method</span>
            <select
              className="rounded-sm border border-slate-300 px-2 py-1 text-sm"
              value={method}
              onChange={(e) => setMethod(e.target.value as "cash" | "check" | "other")}
            >
              <option value="cash">Cash</option>
              <option value="check">Check</option>
              <option value="other">Other</option>
            </select>
          </label>
          <label className="block">
            <span className="block text-xs text-slate-500 mb-1">Reference (optional)</span>
            <input
              className="rounded-sm border border-slate-300 px-2 py-1 text-sm"
              value={reference}
              onChange={(e) => setReference(e.target.value)}
              placeholder="check #, receipt…"
            />
          </label>
          <button
            onClick={() => void record()}
            disabled={busy}
            className="rounded-sm px-3 py-1.5 text-sm text-white disabled:opacity-50"
            style={{ background: brand }}
          >
            Record
          </button>
          <button
            onClick={() => void voidCharge()}
            disabled={busy}
            className="rounded-sm border px-3 py-1.5 text-sm text-red-600 border-red-300 hover:bg-red-50 disabled:opacity-50"
          >
            Void
          </button>
          {msg && <span className="text-sm text-red-600">{msg}</span>}
        </div>
      )}
    </li>
  );
}
