import { useCallback, useEffect, useRef, useState, type FormEvent } from "react";
import type { components } from "@harbor/core";
import { api } from "../auth/csrf";
import { useFlash } from "../flash/FlashProvider";
import { serverField, serverMessage } from "../lib/apiCall";
import { centsToDollars, dollarsToCents, formatMoment, money } from "../lib/format";
import { glCodeUsable } from "../lib/glCode";
import { useAutosave } from "../lib/useAutosave";
import { useIndexUrlState, type IndexUrlConfig } from "../lib/indexUrlState";
import { localDirectory, type LocalDirectorySpec } from "../lib/localDirectory";
import { StateGlyph } from "../tideline/StateGlyph";
import { Button } from "../ui/Button";
import { FilterSelect } from "../ui/FilterSelect";
import { IndexPage, type IndexPageView } from "../ui/IndexPage";
import { RestoreConflictDialog, type RestoreConflict } from "../ui/RestoreConflictDialog";
import { SaveStatus } from "../ui/SaveStatus";
import type { SortableTableColumn } from "../ui/SortableTable";
import { GLCodeSelect } from "../ui/GLCodeSelect";

type Product = components["schemas"]["Product"];
type GLCode = components["schemas"]["GLCode"];

type OnlineSale = Product["onlineSale"];
type Draft = { name: string; unit: string; price: string; glCodeId: string | null; active: boolean; onlineSale: OnlineSale };

// The Sell online choices, in the admin's words.
export const ONLINE_SALE_LABELS: Record<OnlineSale, string> = {
  off: "Not online",
  members: "Signed-in customers",
  anyone: "Anyone with an email",
};

const ONLINE_SALES = Object.keys(ONLINE_SALE_LABELS) as OnlineSale[];

type ProductView = "all" | "active" | "inactive" | "archived";
type ProductSort = "position" | "name" | "price" | "status" | "online" | "glCode" | "sold" | "removed";
type ProductFilter = "online";

const VIEWS: readonly IndexPageView<ProductView>[] = [
  { key: "all", label: "All" },
  { key: "active", label: "Active" },
  { key: "inactive", label: "Inactive" },
  { key: "archived", label: "Archived" },
];

const URL_CONFIG: IndexUrlConfig<ProductView, ProductSort, ProductFilter> = {
  views: VIEWS.map((v) => v.key),
  sorts: {
    position: {},
    name: {},
    price: {},
    status: {},
    online: {},
    glCode: {},
    sold: { defaultDir: "desc" },
    removed: { defaultDir: "desc" },
  },
  // The order in which the Sell page shows the products.
  defaultSort: "position",
  filters: { online: { values: ONLINE_SALES } },
};

function statusLabel(p: Product): string {
  if (!p.active) return "Inactive";
  return p.glCodeUsable ? "Active" : "Needs a GL code";
}

const DIRECTORY: LocalDirectorySpec<Product, ProductView, ProductSort, ProductFilter> = {
  views: {
    all: (p) => !p.removedAt,
    active: (p) => !p.removedAt && p.active,
    inactive: (p) => !p.removedAt && !p.active,
    archived: (p) => Boolean(p.removedAt),
  },
  filters: { online: (p, value) => p.onlineSale === value },
  searchText: (p) => [p.name, p.glCode],
  sorts: {
    position: (p) => p.position,
    name: (p) => p.name,
    price: (p) => p.priceCents,
    status: statusLabel,
    online: (p) => ONLINE_SALE_LABELS[p.onlineSale],
    glCode: (p) => p.glCode,
    sold: (p) => p.saleCount,
    removed: (p) => p.removedAt,
  },
};

const ROW_ACTION = "text-sm text-tideline-slate underline underline-offset-3 hover:text-tideline-abyss";

// The refusals the form can show under an input; any other field is flashed.
const INLINE_FIELDS = new Set(["name", "unit", "priceCents", "glCodeId", "onlineSale"]);

const EMPTY: Draft = { name: "", unit: "each", price: "", glCodeId: null, active: false, onlineSale: "off" };

function draftOf(p: Product): Draft {
  return { name: p.name, unit: p.unit, price: centsToDollars(p.priceCents), glCodeId: p.glCodeId, active: p.active, onlineSale: p.onlineSale };
}

// AdminProducts is the counter-sale catalog: ice, bait, a pump-out, shower tokens. Each product
// has a price per unit and a GL code. An active product needs a usable GL code (the server
// checks it too). A product that was sold cannot be deleted; make it inactive instead.
export default function AdminProducts() {
  const flash = useFlash();
  const url = useIndexUrlState(URL_CONFIG);
  const archivedView = url.state.view === "archived";
  // Archived products are in the same list. `removedAt` puts them in the Archived tab.
  const [products, setProducts] = useState<Product[]>([]);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [restoreConflict, setRestoreConflict] = useState<RestoreConflict | null>(null);
  const [codes, setCodes] = useState<GLCode[]>([]);
  const [adding, setAdding] = useState(false);
  const [editing, setEditing] = useState<string | null>(null);

  const load = useCallback(async () => {
    setLoadError(null);
    const [active, archived] = await Promise.all([
      api.GET("/admin/products"),
      api.GET("/admin/products", { params: { query: { archived: true } } }),
    ]);
    setLoading(false);
    if (!active.data || !archived.data) {
      setLoadError(serverMessage(active.error ?? archived.error) ?? "Could not load products.");
      return;
    }
    setProducts([...active.data, ...archived.data]);
  }, []);
  useEffect(() => {
    void load();
    void api.GET("/admin/gl-codes").then(({ data }) => setCodes(data ?? []));
  }, [load]);

  const openEdit = (p: Product) => {
    setAdding(false);
    setEditing(p.id);
  };

  const createGLCode = useCallback(
    async (code: string): Promise<GLCode | null> => {
      const { data, error, response } = await api.POST("/admin/gl-codes", { body: { code } });
      if (!response.ok || !data) {
        flash.error(serverMessage(error) ?? "Couldn't create that GL code.");
        return null;
      }
      setCodes((prev) => (prev.some((c) => c.id === data.id) ? prev.map((c) => (c.id === data.id ? data : c)) : [...prev, data]));
      return data;
    },
    [flash],
  );

  async function remove(p: Product) {
    if (!window.confirm(`Delete ${p.name}?`)) return;
    const { error, response } = await api.DELETE("/admin/products/{id}", { params: { path: { id: p.id } } });
    if (!response.ok) {
      flash.error(serverMessage(error) ?? "Couldn't delete the product.");
      return;
    }
    flash.success(`${p.name} deleted.`);
    void load();
  }

  async function restoreProduct(p: Product) {
    const { data, error, response } = await api.POST("/admin/products/{id}/restore", { params: { path: { id: p.id } } });
    if (response.ok && data) {
      flash.success(`${data.name} restored.`);
      await load();
      return;
    }
    const msg = serverMessage(error) ?? "Couldn't restore the product.";
    if (response.status === 400 && serverField(error) === "name") {
      setRestoreConflict({ id: p.id, currentValue: p.name, message: msg });
      return;
    }
    flash.error(msg);
  }

  async function restoreProductWithRename(id: string, newName: string): Promise<{ ok: true } | { ok: false; message: string }> {
    const { data, error, response } = await api.POST("/admin/products/{id}/restore", {
      params: { path: { id } },
      body: { name: newName },
    });
    if (response.ok && data) {
      flash.success(`${data.name} restored.`);
      await load();
      return { ok: true };
    }
    return { ok: false, message: serverMessage(error) ?? "Couldn't restore the product." };
  }

  const directory = localDirectory(products, url.state, DIRECTORY);
  const editingProduct = products.find((p) => p.id === editing);
  const onlineSale = typeof url.state.filters.online === "string" ? url.state.filters.online : "";

  const columns: SortableTableColumn<Product>[] = [
    { key: "name", label: "Product", sortable: true, locked: true, render: (p) => p.name },
    {
      key: "price",
      label: "Price",
      sortable: true,
      tabular: true,
      render: (p) => `${money(p.priceCents)} / ${p.unit}`,
    },
    {
      key: "status",
      label: "Status",
      sortable: true,
      render: (p) => (
        <StateGlyph
          size="sm"
          state={!p.active ? "open" : p.glCodeUsable ? "held" : "lapses_soon"}
          label={statusLabel(p)}
        />
      ),
    },
    { key: "online", label: "Sold online", sortable: true, render: (p) => ONLINE_SALE_LABELS[p.onlineSale] },
    {
      key: "glCode",
      label: "GL code",
      sortable: true,
      render: (p) => <span className="tideline-mono">{p.glCode || "—"}</span>,
    },
    { key: "sold", label: "Times sold", sortable: true, tabular: true, align: "right", render: (p) => p.saleCount },
    ...(archivedView
      ? [
          {
            key: "removed",
            label: "Removed",
            sortable: true,
            tabular: true,
            render: (p: Product) => formatMoment(p.removedAt),
          },
          {
            key: "actions",
            label: "Actions",
            render: (p: Product) => (
              <button type="button" className={ROW_ACTION} onClick={() => void restoreProduct(p)}>
                Restore
              </button>
            ),
          },
        ]
      : [
          {
            key: "actions",
            label: "Actions",
            render: (p: Product) => (
              <span className="flex items-center gap-3">
                <button type="button" className={ROW_ACTION} aria-label={`Edit ${p.name}`} onClick={() => openEdit(p)}>
                  Edit
                </button>
                {p.saleCount === 0 && (
                  <button type="button" className={ROW_ACTION} aria-label={`Delete ${p.name}`} onClick={() => void remove(p)}>
                    Delete
                  </button>
                )}
              </span>
            ),
          },
        ]),
  ];

  return (
    <>
      <IndexPage<Product, ProductView>
        title="Products"
        subtitle="What staff sell at the counter, by the unit. Each product books to a GL code."
        primaryAction={{
          label: "New product",
          disabled: adding,
          onClick: () => {
            setEditing(null);
            setAdding(true);
          },
        }}
        aboveTable={
          adding ? (
            <ProductForm
              codes={codes}
              onCreateCode={createGLCode}
              onCancel={() => setAdding(false)}
              onSaved={() => {
                // Convention #18: a create collapses the form and shows the new item in the list.
                setAdding(false);
                void load();
              }}
            />
          ) : editingProduct ? (
            <ProductForm
              key={editingProduct.id}
              product={editingProduct}
              codes={codes}
              onCreateCode={createGLCode}
              onDone={() => setEditing(null)}
              onSaved={(saved) => setProducts((prev) => prev.map((x) => (x.id === saved.id ? saved : x)))}
            />
          ) : undefined
        }
        items={directory.items}
        meta={directory.meta}
        columns={columns}
        getRowId={(p) => p.id}
        getRowLabel={(p) => p.name}
        onRowOpen={archivedView ? undefined : openEdit}
        views={VIEWS}
        viewsLabel="Product views"
        onViewChange={(view) => {
          setEditing(null);
          url.setView(view);
        }}
        searchValue={url.state.q}
        onSearchChange={(q) => url.setQuery(q)}
        searchLabel="Search products"
        searchPlaceholder="Search name or GL code"
        filters={
          <FilterSelect
            label="Filter by online sale"
            allLabel="All online settings"
            value={onlineSale}
            onChange={(value) => url.setFilter("online", value)}
            options={ONLINE_SALES.map((value) => ({ value, label: ONLINE_SALE_LABELS[value] }))}
          />
        }
        onSortChange={(sort) => url.setSort(sort)}
        onPageChange={(page) => url.setPage(page)}
        loading={loading}
        error={loadError}
        onRetry={() => void load()}
        emptyMessage={
          archivedView
            ? "No archived products."
            : products.some((p) => !p.removedAt)
              ? "No products match these filters."
              : "No products yet. Add the first one."
        }
        storageKey="products"
      />
      {restoreConflict && (
        <RestoreConflictDialog
          itemType="product"
          fieldLabel="Name"
          conflict={restoreConflict}
          maxLength={100}
          onRestore={restoreProductWithRename}
          onClose={() => setRestoreConflict(null)}
        />
      )}
    </>
  );
}

// ProductForm creates a product (explicit Add product button) or edits one in place.
// Edits autosave and Done flushes pending changes before closing the panel.
function ProductForm({
  product,
  codes,
  onCreateCode,
  onSaved,
  onDone,
  onCancel,
}: {
  product?: Product;
  codes: GLCode[];
  onCreateCode: (code: string) => Promise<GLCode | null>;
  onSaved: (p: Product) => void;
  onDone?: () => void;
  onCancel?: () => void;
}) {
  const flash = useFlash();
  const initialDraft = product ? draftOf(product) : EMPTY;
  const [, setSaved] = useState<Draft>(initialDraft);
  const savedRef = useRef<Draft>(initialDraft);
  const [d, setD] = useState<Draft>(initialDraft);
  const draftRef = useRef<Draft>(initialDraft);
  const [activeTouched, setActiveTouched] = useState(!!product);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState<{ field?: string; message: string } | null>(null);
  const formRef = useRef<HTMLFormElement>(null);
  const idp = product ? `p-${product.id}` : "p-new";

  const glOk = glCodeUsable(codes.find((c) => c.id === d.glCodeId));
  const set = (patch: Partial<Draft>) => {
    const next = { ...draftRef.current, ...patch };
    draftRef.current = next;
    setD(next);
    return next;
  };

  const validateDraft = useCallback((): boolean => {
    const cur = draftRef.current;
    const cents = dollarsToCents(cur.price.trim() || "0");
    if (!cur.name.trim()) {
      setErr({ field: "name", message: "Enter a name." });
      return false;
    }
    if (Number.isNaN(cents) || cents < 0) {
      setErr({ field: "priceCents", message: "Enter a price of $0.00 or more." });
      return false;
    }
    if (!cur.glCodeId) {
      setErr({ field: "glCodeId", message: "Choose a GL code." });
      return false;
    }
    return true;
  }, []);

  const saveEdit = useCallback(async () => {
    if (!product) return { ok: true };
    const cur = draftRef.current;
    if (JSON.stringify(cur) === JSON.stringify(savedRef.current)) return { ok: true };
    const cents = dollarsToCents(cur.price.trim() || "0");
    const body = {
      name: cur.name.trim(),
      unit: cur.unit.trim() || "each",
      priceCents: cents,
      glCodeId: cur.glCodeId!,
      active: cur.active,
      onlineSale: cur.onlineSale,
    };
    const res = await api.PUT("/admin/products/{id}", { params: { path: { id: product.id } }, body });
    if (!res.response.ok || !res.data) {
      const message = serverMessage(res.error) ?? "Couldn't save the product.";
      const field = serverField(res.error);
      if (field && INLINE_FIELDS.has(field)) {
        setErr({ field, message });
        return { ok: false, error: "Could not save the product." };
      }
      setErr(null);
      return { ok: false, error: message };
    }
    const next = draftOf(res.data);
    savedRef.current = next;
    setSaved(next);
    if (JSON.stringify(draftRef.current) === JSON.stringify(cur)) {
      draftRef.current = next;
      setD(next);
      setErr(null);
    }
    onSaved(res.data);
    return { ok: true };
  }, [onSaved, product]);

  const autosave = useAutosave({
    save: saveEdit,
    validate: validateDraft,
    enabled: !!product,
  });
  const { reset: resetAutosave } = autosave;

  const prevProductId = useRef(product?.id);
  useEffect(() => {
    if (prevProductId.current === product?.id) return;
    prevProductId.current = product?.id;
    const next = product ? draftOf(product) : EMPTY;
    savedRef.current = next;
    setSaved(next);
    draftRef.current = next;
    setD(next);
    setActiveTouched(!!product);
    setErr(null);
    resetAutosave();
  }, [product, resetAutosave]);

  // The form opens above the list. Bring it into view when the row is far down the page.
  useEffect(() => {
    formRef.current?.scrollIntoView?.({ block: "nearest" });
  }, []);

  async function submitCreate(e: FormEvent) {
    e.preventDefault();
    setErr(null);
    const cur = draftRef.current;
    const cents = dollarsToCents(cur.price.trim() || "0");
    if (!cur.name.trim()) return setErr({ field: "name", message: "Enter a name." });
    if (Number.isNaN(cents) || cents < 0) return setErr({ field: "priceCents", message: "Enter a price of $0.00 or more." });
    if (!cur.glCodeId) return setErr({ field: "glCodeId", message: "Choose a GL code." });
    const body = {
      name: cur.name.trim(),
      unit: cur.unit.trim() || "each",
      priceCents: cents,
      glCodeId: cur.glCodeId,
      active: cur.active,
      onlineSale: cur.onlineSale,
    };
    setBusy(true);
    const res = await api.POST("/admin/products", { body });
    setBusy(false);
    if (!res.response.ok || !res.data) {
      const message = serverMessage(res.error) ?? "Couldn't save the product.";
      const field = serverField(res.error);
      setErr({ field, message });
      // A field with no input of its own here (position, or none) still says what was wrong.
      if (!field || !INLINE_FIELDS.has(field)) flash.error(message);
      return;
    }
    flash.success(`${res.data.name} added.`);
    const next = draftOf(res.data);
    savedRef.current = next;
    setSaved(next);
    draftRef.current = next;
    setD(next);
    onSaved(res.data);
  }

  async function handleDone() {
    if (await autosave.flush()) {
      onDone?.();
    }
  }

  const msg = (f: string) => (err?.field === f ? <p className="mt-1 text-xs text-red-600">{err.message}</p> : null);
  const border = (f: string) => (err?.field === f ? "border-red-500" : "border-slate-300");

  return (
    <form
      ref={formRef}
      onSubmit={(e) => {
        if (product) {
          e.preventDefault();
          void autosave.flush();
          return;
        }
        void submitCreate(e);
      }}
      className="space-y-3 rounded-xl border border-tideline-line bg-tideline-paper p-4"
      aria-label={product ? `Edit ${product.name}` : "New product"}
    >
      <h2 className="text-sm font-semibold text-tideline-abyss">{product ? `Edit ${product.name}` : "New product"}</h2>
      <div className="grid gap-3 sm:grid-cols-3">
        <label className="text-sm sm:col-span-2">
          <span className="mb-1 block text-slate-600">Name</span>
          <input
            className={`w-full rounded-lg border px-3 py-2 ${border("name")}`}
            value={d.name}
            onChange={(e) => {
              const val = e.target.value;
              set({ name: val });
              if (!product) return;
              if (!val.trim()) {
                setErr({ field: "name", message: "Enter a name." });
                return;
              }
              if (err?.field === "name") setErr(null);
              autosave.schedule();
            }}
            onBlur={() => {
              if (product) void autosave.flush();
            }}
            aria-label="Name"
            maxLength={100}
          />
          {msg("name")}
        </label>
        <label className="text-sm">
          <span className="mb-1 block text-slate-600">Unit</span>
          <input
            className={`w-full rounded-lg border px-3 py-2 ${border("unit")}`}
            value={d.unit}
            onChange={(e) => {
              set({ unit: e.target.value });
              if (!product) return;
              if (err?.field === "unit") setErr(null);
              autosave.schedule();
            }}
            onBlur={() => {
              if (product) void autosave.flush();
            }}
            aria-label="Unit"
            placeholder="each, bag, hour"
            maxLength={30}
          />
          {msg("unit")}
        </label>
        <label className="text-sm">
          <span className="mb-1 block text-slate-600">Price (USD per unit)</span>
          <input
            className={`w-full rounded-lg border px-3 py-2 ${border("priceCents")}`}
            inputMode="decimal"
            value={d.price}
            onChange={(e) => {
              const val = e.target.value;
              set({ price: val });
              if (!product) return;
              const cents = dollarsToCents(val.trim() || "0");
              if (Number.isNaN(cents) || cents < 0) {
                setErr({ field: "priceCents", message: "Enter a price of $0.00 or more." });
                return;
              }
              if (err?.field === "priceCents") setErr(null);
              autosave.schedule();
            }}
            onBlur={() => {
              if (product) void autosave.flush();
            }}
            aria-label="Price"
            placeholder="5.00"
          />
          {msg("priceCents")}
        </label>
        <div className="text-sm sm:col-span-2">
          <label htmlFor={`${idp}-gl`} className="mb-1 block text-slate-600">GL code</label>
          <GLCodeSelect
            id={`${idp}-gl`}
            codes={codes}
            value={d.glCodeId}
            error={err?.field === "glCodeId" ? err.message : undefined}
            onCreate={onCreateCode}
            onChange={(id, code) => {
              const entry = codes.find((c) => c.id === id) ?? (id ? { code, active: true } : null);
              // A new product turns Active on by itself when a usable code is chosen, until set by hand.
              const usable = glCodeUsable(entry);
              const next = {
                ...draftRef.current,
                glCodeId: id,
                active: !activeTouched && usable ? true : draftRef.current.active,
              };
              draftRef.current = next;
              setD(next);
              if (!product) return;
              if (!id) {
                setErr({ field: "glCodeId", message: "Choose a GL code." });
                return;
              }
              if (err?.field === "glCodeId") setErr(null);
              void autosave.saveNow();
            }}
          />
          {msg("glCodeId")}
        </div>
      </div>
      <div className="text-sm sm:max-w-sm">
        <label htmlFor={`${idp}-online`} className="mb-1 block text-slate-600">Sell online</label>
        <select
          id={`${idp}-online`}
          className={`w-full rounded-lg border px-3 py-2 ${border("onlineSale")}`}
          value={d.onlineSale}
          onChange={(e) => {
            set({ onlineSale: e.target.value as OnlineSale });
            if (!product) return;
            if (err?.field === "onlineSale") setErr(null);
            void autosave.saveNow();
          }}
        >
          {ONLINE_SALES.map((v) => (
            <option key={v} value={v}>{ONLINE_SALE_LABELS[v]}</option>
          ))}
        </select>
        <p className="mt-1 text-xs text-slate-500">Shows on the harbor's home page and Apply page. It needs Active and a GL code.</p>
        {msg("onlineSale")}
      </div>
      <div className="flex flex-wrap items-center gap-3 text-sm">
        <label className="flex items-center gap-2">
          {/* Active can always be turned off; it can be turned on only with a usable GL code. */}
          <input
            type="checkbox"
            checked={d.active}
            disabled={!d.active && !glOk}
            aria-describedby={!glOk ? `${idp}-active-hint` : undefined}
            onChange={(e) => {
              setActiveTouched(true);
              set({ active: e.target.checked });
              if (product) void autosave.saveNow();
            }}
          />
          Active (on sale)
        </label>
        {!glOk && (
          <span id={`${idp}-active-hint`} className="text-xs text-slate-500">
            Choose a GL code first.
          </span>
        )}
      </div>
      {err && !err.field && (
        <p role="alert" className="text-sm text-red-600">
          {err.message}
        </p>
      )}
      <div className="flex flex-wrap items-center gap-3">
        {product ? (
          <>
            <Button type="button" size="sm" onClick={() => void handleDone()}>
              Done
            </Button>
            <SaveStatus status={autosave.status} error={autosave.error} onRetry={() => void autosave.retry()} />
          </>
        ) : (
          <>
            <Button type="submit" disabled={busy}>
              {busy ? "Adding…" : "Add product"}
            </Button>
            {onCancel && (
              <button type="button" className="text-sm underline text-slate-500" onClick={onCancel}>
                Cancel
              </button>
            )}
          </>
        )}
      </div>
    </form>
  );
}
