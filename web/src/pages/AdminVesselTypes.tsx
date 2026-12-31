import { useCallback, useEffect, useRef, useState, type FormEvent } from "react";
import type { components } from "@harbor/core";
import { usePageTitle } from "../usePageTitle";
import { Link, useNavigate } from "react-router";
import { api } from "../auth/csrf";
import { useBrand } from "../auth/ui";
import { useFlash } from "../flash/FlashProvider";
import { apiCall, serverField, serverMessage } from "../lib/apiCall";
import { formatMoment } from "../lib/format";
import { useFormErrors, fieldBorder, FieldError } from "../lib/formErrors";
import { slugify } from "../lib/slugify";
import { useAutosave } from "../lib/useAutosave";
import { useChangeTracker } from "../lib/useChangeTracker";
import { PageShell } from "../ui/PageShell";
import { RowLink } from "../ui/RowLink";
import { TextField } from "../ui/TextField";
import { Button } from "../ui/Button";
import { RestoreConflictDialog, type RestoreConflict } from "../ui/RestoreConflictDialog";
import { SaveStatus } from "../ui/SaveStatus";
import { Tabs } from "../ui/Tabs";
import { useListDetail } from "../lib/useListDetail";
import { DocumentConfigEditor } from "../ui/DocumentConfigEditor";
import type { DocumentConfig } from "../ui/DocumentField";

type AdminVesselType = components["schemas"]["AdminVesselType"];
type AdminVesselTypeCatalog = components["schemas"]["AdminVesselTypeCatalog"];
type BuiltInVesselField = components["schemas"]["BuiltInVesselField"];
type VesselTypeInput = components["schemas"]["VesselTypeInput"];

type FieldType = "text" | "number" | "date" | "select" | "boolean" | "document";
type ShowMode = "always" | "commercial";
type Requirement = "optional" | "required_to_submit" | "required_to_approve";
type InsuranceShow = "never" | "always" | "commercial";
// The type-level insurance-policy requirement — a SEPARATE enum from the field requirement.
type InsuranceRequirement = "optional" | "required" | "required_if_commercial";

const FIELD_TYPES: FieldType[] = ["text", "number", "date", "select", "boolean", "document"];
const SHOW_OPTIONS: [ShowMode, string][] = [
  ["always", "Always"],
  ["commercial", "When commercial"],
];
const REQUIREMENT_OPTIONS: [Requirement, string][] = [
  ["optional", "Optional"],
  ["required_to_submit", "Required to submit"],
  ["required_to_approve", "Required to approve"],
];
const INSURANCE_SHOW_OPTIONS: [InsuranceShow, string][] = [
  ["never", "Never"],
  ["always", "Always"],
  ["commercial", "When commercial"],
];
const INSURANCE_REQUIREMENT_OPTIONS: [InsuranceRequirement, string][] = [
  ["optional", "Optional"],
  ["required", "Required"],
  ["required_if_commercial", "Required when commercial"],
];

// One field row in the editor. `options` is a CSV string for the input; built-in
// fields carry catalog-fixed label/type (read-only in the UI).
type EditorField = {
  key: string;
  label: string;
  type: FieldType;
  show: ShowMode;
  requirement: Requirement;
  options: string; // CSV
  config?: Record<string, unknown>;
  builtIn: boolean;
};

type Draft = {
  id: string | null;
  name: string;
  slug: string;
  slugTouched: boolean;
  active: boolean;
  builtIn: boolean;
  insuranceShow: InsuranceShow;
  insuranceRequired: InsuranceRequirement;
  fields: EditorField[];
};

const splitCSV = (s: string): string[] => s.split(",").map((o) => o.trim()).filter(Boolean);

// A new type starts with the four vessel numbers. None is required.
const VESSEL_NUMBER_KEYS = ["documentation_number", "registration_number", "hull_id", "serial_number"];

function builtInEditorField(f: BuiltInVesselField): EditorField {
  return {
    key: f.key,
    label: f.label,
    type: f.type,
    show: "always",
    requirement: "optional",
    options: (f.options ?? []).join(", "),
    builtIn: true,
  };
}

function blankDraft(builtInFields: readonly BuiltInVesselField[]): Draft {
  return {
    id: null,
    name: "",
    slug: "",
    slugTouched: false,
    active: true,
    builtIn: false,
    insuranceShow: "commercial",
    insuranceRequired: "required_if_commercial",
    fields: builtInFields.filter((f) => VESSEL_NUMBER_KEYS.includes(f.key)).map(builtInEditorField),
  };
}

function toDraft(t: AdminVesselType): Draft {
  return {
    id: t.id,
    name: t.name,
    slug: t.slug,
    slugTouched: true,
    active: t.active,
    builtIn: t.builtIn,
    insuranceShow: t.insuranceShow,
    insuranceRequired: t.insuranceRequired,
    fields: t.fields.map((f) => ({
      key: f.key,
      label: f.label,
      type: f.type,
      show: f.show,
      requirement: f.requirement,
      options: (f.options ?? []).join(", "),
      config: f.config,
      builtIn: !!f.builtIn,
    })),
  };
}

function computeVesselTypeErrors(d: Draft): Record<string, string> {
  const errs: Record<string, string> = {};
  if (!d.name.trim()) errs.name = "Name is required.";

  d.fields.forEach((f, i) => {
    if (!f.builtIn) {
      if (!f.label.trim()) errs[`field.${i}.label`] = "Label is required.";
      if (f.type === "select" && splitCSV(f.options).length === 0) {
        errs[`field.${i}.options`] = "Add at least one option.";
      }
    }
  });

  const trimmedSlug = d.slug.trim();
  if (!d.builtIn && d.slugTouched && trimmedSlug && !/^[a-z0-9]+(?:-[a-z0-9]+)*$/.test(trimmedSlug)) {
    errs.slug = "Use lowercase letters, numbers, and hyphens.";
  }
  return errs;
}

function buildVesselTypeBody(d: Draft): VesselTypeInput {
  const trimmedSlug = d.slug.trim();
  return {
    name: d.name.trim(),
    slug: d.builtIn ? undefined : trimmedSlug || undefined,
    active: d.active,
    insuranceShow: d.insuranceShow,
    insuranceRequired: d.insuranceRequired,
    fields: d.fields.map((f) => ({
      key: f.key || undefined,
      label: f.builtIn ? undefined : f.label.trim(),
      type: f.type,
      show: f.show,
      requirement: f.requirement,
      options: f.type === "select" && !f.builtIn ? splitCSV(f.options) : undefined,
      config: f.type === "document" ? (f.config as NonNullable<VesselTypeInput["fields"]>[number]["config"]) : undefined,
      builtIn: f.builtIn,
    })),
  };
}

export default function AdminVesselTypes() {
  const brand = useBrand();
  const { key: routeSlug, returnToList } = useListDetail("/console/vessel-types", "slug");
  const nav = useNavigate();
  const [list, setList] = useState<AdminVesselType[]>([]);
  const [view, setView] = useState<"active" | "archived">("active");
  const [archived, setArchived] = useState<AdminVesselType[] | null>(null);
  const [restoreConflict, setRestoreConflict] = useState<RestoreConflict | null>(null);
  const [builtInFields, setBuiltInFields] = useState<BuiltInVesselField[]>([]);
  const [listLoaded, setListLoaded] = useState(false);
  const [draft, setDraft] = useState<Draft | null>(null);
  const draftRef = useRef<Draft | null>(null);
  const openedSlugRef = useRef<string | null>(null);
  const [addBuiltInKey, setAddBuiltInKey] = useState("");
  const flash = useFlash();
  const fe = useFormErrors();
  usePageTitle(draft?.name || "Vessel types");

  const setDraftBoth = useCallback((next: Draft | null) => {
    draftRef.current = next;
    setDraft(next);
  }, []);

  const updateDraft = useCallback((updater: (d: Draft) => Draft): Draft | null => {
    const cur = draftRef.current;
    if (!cur) return null;
    const next = updater(cur);
    draftRef.current = next;
    setDraft(next);
    return next;
  }, []);

  const validateEditDraft = useCallback((): boolean => {
    const cur = draftRef.current;
    if (!cur?.id) return true;
    const errs = computeVesselTypeErrors(cur);
    fe.setErrors(errs);
    return Object.keys(errs).length === 0;
  }, [fe]);

  const saveEditDraft = useCallback(async () => {
    const cur = draftRef.current;
    if (!cur?.id) return { ok: true };
    const body = buildVesselTypeBody(cur);
    const res = await api.PUT("/admin/vessel-types/{id}", {
      params: { path: { id: cur.id } },
      body,
    });
    if (!res.response.ok) {
      if (res.response.status === 409) {
        const msg = "That link is already in use — pick another.";
        fe.setFieldError("slug", msg);
        return { ok: false, error: msg };
      }
      const msg = serverMessage(res.error);
      if (res.response.status === 400) {
        const field = serverField(res.error);
        if (field && msg) fe.setFieldError(field, msg);
        return { ok: false, error: msg ?? "Could not save changes." };
      }
      return { ok: false, error: msg ?? "Could not save changes." };
    }
    fe.clearAll();
    const saved = res.data as AdminVesselType | undefined;
    if (saved) {
      setList((prev) => prev.map((x) => (x.id === saved.id ? saved : x)));
      if (saved.slug && openedSlugRef.current && saved.slug !== openedSlugRef.current) {
        openedSlugRef.current = saved.slug;
        nav(`/console/vessel-types/${saved.slug}`, { replace: true });
      }
    }
    return { ok: true };
  }, [fe, nav]);

  const autosave = useAutosave({
    save: saveEditDraft,
    validate: validateEditDraft,
    enabled: !!draft?.id,
  });
  const { reset: resetAutosave } = autosave;

  const load = useCallback(async () => {
    const { data } = await api.GET("/admin/vessel-types");
    const cat = data as AdminVesselTypeCatalog | undefined;
    setList(cat?.types ?? []);
    setBuiltInFields(cat?.builtInFields ?? []);
    setListLoaded(true);
  }, []);
  const loadArchived = useCallback(async () => {
    const { data, response } = await api.GET("/admin/vessel-types", { params: { query: { archived: true } } });
    if (!response.ok) {
      flash.error("Couldn't load archived vessel types.");
      setArchived([]);
      return;
    }
    const cat = data as AdminVesselTypeCatalog | undefined;
    setArchived(cat?.types ?? []);
  }, [flash]);
  useEffect(() => {
    void load();
  }, [load]);

  // URL-driven selection: open the type named in /admin/vessel-types/:slug.
  // No slug → the builder stays closed unless the user clicks "New". Close it only when the
  // URL changes to the list (useChangeTracker): this effect also runs when the list loads.
  const slugChange = useChangeTracker(routeSlug);
  useEffect(() => {
    let cancelled = false;
    const slugChanged = slugChange();
    if (!routeSlug) {
      if (slugChanged) {
        resetAutosave();
        fe.clearAll();
        openedSlugRef.current = null;
        setDraftBoth(null);
      }
      return;
    }
    // Already showing the requested type — do not overwrite in-progress edits or re-open on list updates.
    if (draftRef.current?.id && (!slugChanged || draftRef.current.slug === routeSlug || openedSlugRef.current === routeSlug)) {
      return;
    }
    if (!listLoaded) return;
    const found = list.find((t) => t.slug === routeSlug);
    if (found) {
      resetAutosave();
      fe.clearAll();
      openedSlugRef.current = found.slug;
      setDraftBoth(toDraft(found));
      return;
    }
    // Not in the loaded list — fetch by slug (covers stale lists / direct links).
    void api
      .GET("/admin/vessel-types/by-slug/{slug}", { params: { path: { slug: routeSlug } } })
      .then(({ data, response }) => {
        if (cancelled) return;
        if (response.status === 200 && data) {
          const loaded = data as AdminVesselType;
          resetAutosave();
          fe.clearAll();
          openedSlugRef.current = loaded.slug;
          setDraftBoth(toDraft(loaded));
        } else {
          flash.error("That vessel type wasn't found.");
          resetAutosave();
          openedSlugRef.current = null;
          setDraftBoth(null);
        }
      });
    return () => {
      cancelled = true;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [routeSlug, listLoaded, list]);

  const upText = (updater: (d: Draft) => Draft, fieldKey?: string) => {
    const next = updateDraft(updater);
    if (!next) return;
    if (!next.id) {
      if (fieldKey) fe.clearField(fieldKey);
      return;
    }
    const errs = computeVesselTypeErrors(next);
    if (fieldKey && errs[fieldKey]) {
      fe.setFieldError(fieldKey, errs[fieldKey]);
      if (autosave.status === "saved" || autosave.status === "pending") autosave.reset();
      return;
    }
    if (fieldKey) fe.clearField(fieldKey);
    if (Object.keys(errs).length > 0) {
      if (autosave.status === "saved" || autosave.status === "pending") autosave.reset();
      return;
    }
    fe.clearAll();
    autosave.schedule();
  };

  const upDiscrete = (updater: (d: Draft) => Draft, fieldKey?: string) => {
    if (fieldKey) fe.clearField(fieldKey);
    const next = updateDraft(updater);
    if (next?.id) void autosave.saveNow();
  };

  function setName(name: string) {
    upText((d) => {
      const next = { ...d, name };
      if (!d.id && !d.slugTouched && !d.builtIn) next.slug = slugify(name);
      return next;
    }, "name");
  }
  function setSlug(slug: string) {
    upText((d) => ({ ...d, slug, slugTouched: true }), "slug");
  }

  function updFieldDiscrete(i: number, patch: Partial<EditorField>) {
    upDiscrete((d) => ({ ...d, fields: d.fields.map((f, j) => (j === i ? { ...f, ...patch } : f)) }));
  }
  function updFieldText(i: number, patch: Partial<EditorField>, fieldKey?: string) {
    upText((d) => ({ ...d, fields: d.fields.map((f, j) => (j === i ? { ...f, ...patch } : f)) }), fieldKey);
  }
  function removeField(i: number) {
    if (!draftRef.current) return;
    fe.clearPrefix("field.");
    upDiscrete((d) => ({ ...d, fields: d.fields.filter((_, j) => j !== i) }));
  }
  function moveField(i: number, dir: -1 | 1) {
    if (!draftRef.current) return;
    const j = i + dir;
    if (j < 0 || j >= draftRef.current.fields.length) return;
    fe.clearPrefix("field.");
    upDiscrete((d) => {
      const f = [...d.fields];
      [f[i], f[j]] = [f[j], f[i]];
      return { ...d, fields: f };
    });
  }
  function addBuiltInField() {
    if (!draftRef.current || !addBuiltInKey) return;
    const cf = builtInFields.find((b) => b.key === addBuiltInKey);
    if (!cf) return;
    fe.clearPrefix("field.");
    setAddBuiltInKey("");
    upDiscrete((d) => ({
      ...d,
      fields: [
        ...d.fields,
        builtInEditorField(cf),
      ],
    }));
  }
  function addCustomField() {
    if (!draftRef.current) return;
    fe.clearPrefix("field.");
    updateDraft((d) => ({
      ...d,
      fields: [
        ...d.fields,
        { key: "", label: "", type: "text", show: "always", requirement: "optional", options: "", builtIn: false },
      ],
    }));
    // Do not save yet: the new row starts with an empty label.
    if (draftRef.current.id && (autosave.status === "saved" || autosave.status === "pending")) {
      autosave.reset();
    }
  }

  async function createVesselType(e: FormEvent) {
    e.preventDefault();
    const cur = draftRef.current;
    if (!cur || cur.id) return;
    fe.clearAll();

    const errs = computeVesselTypeErrors(cur);
    if (Object.keys(errs).length > 0) {
      for (const [k, v] of Object.entries(errs)) fe.setFieldError(k, v);
      flash.error("Please fix the highlighted fields.");
      const order = ["name", "slug"];
      cur.fields.forEach((_, i) => order.push(`field.${i}.label`, `field.${i}.options`));
      const firstKey = order.find((k) => k in errs);
      const idFor = (k: string) =>
        k.startsWith("field.") ? `vt-${k.replace(/\./g, "-")}` : `vt-${k}`;
      if (firstKey) {
        const el = document.getElementById(idFor(firstKey));
        el?.scrollIntoView({ block: "center" });
        el?.focus();
      }
      return;
    }

    const body = buildVesselTypeBody(cur);
    await apiCall(
      () => api.POST("/admin/vessel-types", { body }),
      {
        flash,
        success: "Vessel type saved.",
        onSuccess: () => {
          void load();
          setDraftBoth(null);
          returnToList();
        },
        onError: (status, data) => {
          if (status === 409) {
            fe.setFieldError("slug", "That link is already in use — pick another.");
            const el = document.getElementById("vt-slug");
            el?.scrollIntoView({ block: "center" });
            el?.focus();
            return true; // suppress the generic flash — shown as an inline slug error
          }
          if (status === 400) {
            const msg = serverMessage(data);
            const field = serverField(data);
            if (field && msg) {
              fe.setFieldError(field, msg);
              const elId = field.startsWith("field.") ? `vt-${field.replace(/\./g, "-")}` : `vt-${field}`;
              const el = document.getElementById(elId);
              el?.scrollIntoView({ block: "center" });
              el?.focus();
              return true;
            }
            return false;
          }
          return false;
        },
      },
    );
  }

  async function doneEdit() {
    const ok = await autosave.flush();
    if (ok) {
      openedSlugRef.current = null;
      setDraftBoth(null);
      returnToList();
    }
  }

  async function del(id: string, slug: string) {
    const { response } = await api.DELETE("/admin/vessel-types/{id}", { params: { path: { id } } });
    if (response.status === 204) {
      await load();
      if (view === "archived") await loadArchived();
      if (draft?.slug === slug) returnToList();
    } else if (response.status === 409) {
      flash.error("This type is in use by a vessel and can't be deleted.");
    } else {
      flash.error("Couldn't delete that vessel type.");
    }
  }

  async function restoreVesselType(t: AdminVesselType) {
    const { data, error, response } = await api.POST("/admin/vessel-types/{id}/restore", { params: { path: { id: t.id } } });
    if (response.ok && data) {
      flash.success(`${data.name} restored.`);
      await Promise.all([load(), loadArchived()]);
      return;
    }
    const msg = serverMessage(error) ?? "Couldn't restore that vessel type.";
    if (response.status === 400 && serverField(error) === "slug") {
      setRestoreConflict({ id: t.id, currentValue: t.slug, message: msg });
      return;
    }
    flash.error(msg);
  }

  async function restoreVesselTypeWithSlug(id: string, newSlug: string): Promise<{ ok: true } | { ok: false; message: string }> {
    const { data, error, response } = await api.POST("/admin/vessel-types/{id}/restore", {
      params: { path: { id } },
      body: { slug: newSlug },
    });
    if (response.ok && data) {
      flash.success(`${data.name} restored.`);
      await Promise.all([load(), loadArchived()]);
      return { ok: true };
    }
    return { ok: false, message: serverMessage(error) ?? "Couldn't restore that vessel type." };
  }

  // Built-in fields available to add (not already on the draft).
  const availableBuiltIns = builtInFields.filter(
    (b) => !(draft?.fields ?? []).some((f) => f.key === b.key),
  );

  return (
    <PageShell
      title="Vessel types"
      subtitle="Configure the kinds of vessels customers register — which details you collect, what's required, and the insurance rules — per type."
      maxWidth="max-w-3xl"
    >
      {!draft && (
        <>
          <div className="mb-4 flex flex-wrap items-center justify-between gap-2">
            <Tabs
              label="Vessel type view"
              brand={brand}
              value={view}
              onChange={(k) => {
                setView(k);
                if (k === "archived") void loadArchived();
              }}
              tabs={[
                { key: "active", label: "Active" },
                { key: "archived", label: "Archived" },
              ]}
            />
            {view === "active" && (
              <Button
                onClick={() => {
                  resetAutosave();
                  fe.clearAll();
                  openedSlugRef.current = null;
                  setDraftBoth(blankDraft(builtInFields));
                }}
              >
                New vessel type
              </Button>
            )}
          </div>
          {view === "archived" ? (
            archived === null ? (
              <p className="text-sm text-slate-400">Loading…</p>
            ) : archived.length === 0 ? (
              <p className="rounded-xl border bg-white px-4 py-3 text-sm text-slate-400">No archived vessel types.</p>
            ) : (
              <ul className="divide-y rounded-xl border bg-white" aria-label="Archived vessel types">
                {archived.map((t) => (
                  <li key={t.id} className="flex flex-wrap items-center justify-between gap-3 px-4 py-3">
                    <div className="min-w-0">
                      <div className="font-medium text-slate-800">{t.name}</div>
                      <div className="text-xs text-slate-400">
                        Link: {t.slug} · {t.fields.length} field{t.fields.length === 1 ? "" : "s"} · Removed {formatMoment(t.removedAt)}
                      </div>
                    </div>
                    <Button type="button" variant="secondary" size="sm" onClick={() => void restoreVesselType(t)}>
                      Restore
                    </Button>
                  </li>
                ))}
              </ul>
            )
          ) : (
            <ul className="divide-y rounded-xl border bg-white">
              {list.map((t) => (
                <RowLink
                  key={t.id}
                  to={`/console/vessel-types/${t.slug}`}
                  actions={
                    !t.builtIn ? (
                      <button onClick={() => void del(t.id, t.slug)} className="text-sm text-red-600 hover:underline">
                        delete
                      </button>
                    ) : undefined
                  }
                >
                  <div>
                    <div className="font-medium text-slate-800">
                      {t.name}
                      <span className="ml-2 rounded-sm bg-slate-100 px-2 py-0.5 text-xs text-slate-500">
                        {t.builtIn ? "built-in" : "custom"}
                      </span>
                      {!t.active && (
                        <span className="ml-2 rounded-sm bg-slate-200 px-2 py-0.5 text-xs text-slate-500">inactive</span>
                      )}
                    </div>
                    <div className="text-xs text-slate-400">
                      {t.fields.length} field{t.fields.length === 1 ? "" : "s"} · {t.vesselCount} vessel
                      {t.vesselCount === 1 ? "" : "s"}
                    </div>
                  </div>
                </RowLink>
              ))}
              {list.length === 0 && (
                <li className="px-4 py-3 text-slate-400 text-sm">No vessel types yet. Create one above.</li>
              )}
            </ul>
          )}
        </>
      )}

      {draft && (
        <form
          onSubmit={(e) => {
            if (draft.id) {
              e.preventDefault();
              void autosave.flush();
              return;
            }
            void createVesselType(e);
          }}
          className="rounded-xl border bg-white p-5 space-y-5"
        >
          <div className="text-sm mb-3">
            <Link to="/console/vessel-types" className="hover:underline" style={{ color: brand }}>
              Vessel types
            </Link>
            <span className="text-slate-400"> / </span>
            <span className="text-slate-500">{draft.name || "New vessel type"}</span>
          </div>
          <h2 className="font-semibold text-slate-700">{draft.id ? "Edit vessel type" : "New vessel type"}</h2>

          {/* identity */}
          <div className="grid grid-cols-2 gap-4">
            <div className="col-span-2">
              <TextField
                label="Name"
                id="vt-name"
                required
                value={draft.name}
                onChange={(e) => setName(e.target.value)}
                onBlur={() => {
                  if (draft.id) void autosave.flush();
                }}
                placeholder="Powerboat"
                error={fe.errors.name}
              />
            </div>
            <label className="block col-span-2">
              <span className="block text-sm text-slate-600 mb-1">Link / slug</span>
              <input
                id="vt-slug"
                className={`w-full rounded-lg border px-3 py-2 ${fieldBorder(fe.errors.slug)} ${draft.builtIn ? "bg-slate-100 text-slate-500" : ""}`}
                value={draft.slug}
                onChange={(e) => setSlug(e.target.value)}
                onBlur={() => {
                  if (draft.id) void autosave.flush();
                }}
                placeholder="powerboat"
                disabled={draft.builtIn}
                readOnly={draft.builtIn}
              />
              {fe.errors.slug ? (
                <FieldError msg={fe.errors.slug} />
              ) : (
                draft.builtIn && (
                  <span className="block text-xs text-slate-400 mt-1">Built-in types have a fixed link.</span>
                )
              )}
            </label>
            {/* New types are always created active (server hardcodes it); the Active
                toggle only applies when editing an existing type. */}
            {draft.id && (
              <label className="flex items-center gap-2 text-sm text-slate-600">
                <input
                  type="checkbox"
                  checked={draft.active}
                  onChange={(e) => upDiscrete((d) => ({ ...d, active: e.target.checked }))}
                />{" "}
                Active
              </label>
            )}
          </div>

          {/* insurance */}
          <div className="border-t pt-4 grid grid-cols-2 gap-4">
            <span className="font-medium text-slate-700 col-span-2">Insurance</span>
            <label className="block">
              <span className="block text-sm text-slate-600 mb-1">Insurance shown</span>
              <select
                id="vt-insuranceShow"
                className={`w-full rounded-lg border px-3 py-2 ${fieldBorder(fe.errors.insuranceShow)}`}
                value={draft.insuranceShow}
                onChange={(e) => upDiscrete((d) => ({ ...d, insuranceShow: e.target.value as InsuranceShow }), "insuranceShow")}
              >
                {INSURANCE_SHOW_OPTIONS.map(([v, l]) => (
                  <option key={v} value={v}>
                    {l}
                  </option>
                ))}
              </select>
              <FieldError msg={fe.errors.insuranceShow} />
            </label>
            <label className="block">
              <span className="block text-sm text-slate-600 mb-1">Insurance required</span>
              <select
                id="vt-insuranceRequired"
                className={`w-full rounded-lg border px-3 py-2 ${fieldBorder(fe.errors.insuranceRequired)}`}
                value={draft.insuranceRequired}
                onChange={(e) => upDiscrete((d) => ({ ...d, insuranceRequired: e.target.value as InsuranceRequirement }), "insuranceRequired")}
              >
                {INSURANCE_REQUIREMENT_OPTIONS.map(([v, l]) => (
                  <option key={v} value={v}>
                    {l}
                  </option>
                ))}
              </select>
              <FieldError msg={fe.errors.insuranceRequired} />
            </label>
          </div>

          {/* fields */}
          <div className="border-t pt-4">
            <div className="flex items-center justify-between mb-2">
              <span className="font-medium text-slate-700">Information to collect</span>
            </div>
            <div className="space-y-2">
              {draft.fields.map((f, i) => (
                <div key={i} className="rounded-lg border border-slate-200 p-2 space-y-2">
                  <div className="flex flex-wrap gap-2 items-center">
                    {f.builtIn ? (
                      <span className="flex-1 min-w-0 truncate text-sm font-medium text-slate-700">
                        {f.label}
                        <span className="ml-2 rounded-sm bg-slate-100 px-1.5 py-0.5 text-xs text-slate-500">{f.type}</span>
                        <span className="ml-1 rounded-sm bg-slate-100 px-1.5 py-0.5 text-xs text-slate-400">built-in</span>
                      </span>
                    ) : (
                      <>
                        <input
                          id={`vt-field-${i}-label`}
                          className={`flex-1 min-w-0 rounded-sm border px-2 py-1 text-sm ${fieldBorder(fe.errors[`field.${i}.label`])}`}
                          placeholder="Field label (e.g. Sail number)"
                          value={f.label}
                          onChange={(e) => updFieldText(i, { label: e.target.value }, `field.${i}.label`)}
                          onBlur={() => {
                            if (draft.id) void autosave.flush();
                          }}
                        />
                        <select
                          aria-label="Field type"
                          className="rounded-sm border border-slate-300 px-2 py-1 text-sm"
                          value={f.type}
                          onChange={(e) => updFieldDiscrete(i, { type: e.target.value as FieldType })}
                        >
                          {FIELD_TYPES.map((t) => (
                            <option key={t} value={t}>
                              {t}
                            </option>
                          ))}
                        </select>
                      </>
                    )}
                    <label className="flex items-center gap-1 text-xs text-slate-600">
                      Show
                      <select
                        id={`vt-field-${i}-show`}
                        aria-label="Show"
                        className="rounded-sm border border-slate-300 px-1 py-1 text-sm"
                        value={f.show}
                        onChange={(e) => updFieldDiscrete(i, { show: e.target.value as ShowMode })}
                      >
                        {SHOW_OPTIONS.map(([v, l]) => (
                          <option key={v} value={v}>
                            {l}
                          </option>
                        ))}
                      </select>
                    </label>
                    <label className="flex items-center gap-1 text-xs text-slate-600">
                      Required
                      <select
                        id={`vt-field-${i}-requirement`}
                        aria-label="Required"
                        className="rounded-sm border border-slate-300 px-1 py-1 text-sm"
                        value={f.requirement}
                        onChange={(e) => updFieldDiscrete(i, { requirement: e.target.value as Requirement })}
                      >
                        {REQUIREMENT_OPTIONS.map(([v, l]) => (
                          <option key={v} value={v}>
                            {l}
                          </option>
                        ))}
                      </select>
                    </label>
                    <button type="button" onClick={() => moveField(i, -1)} className="text-slate-400 hover:text-slate-600 px-1">
                      ↑
                    </button>
                    <button type="button" onClick={() => moveField(i, 1)} className="text-slate-400 hover:text-slate-600 px-1">
                      ↓
                    </button>
                    <button type="button" onClick={() => removeField(i)} className="text-red-600 text-xs hover:underline">
                      remove
                    </button>
                  </div>
                  <FieldError msg={fe.errors[`field.${i}.label`]} />
                  {!f.builtIn && f.type === "select" && (
                    <>
                      <input
                        id={`vt-field-${i}-options`}
                        className={`w-full rounded-sm border px-2 py-1 text-sm ${fieldBorder(fe.errors[`field.${i}.options`])}`}
                        placeholder="Options, comma-separated (e.g. Small, Medium, Large)"
                        value={f.options}
                        onChange={(e) => updFieldText(i, { options: e.target.value }, `field.${i}.options`)}
                        onBlur={() => {
                          if (draft.id) void autosave.flush();
                        }}
                      />
                      <FieldError msg={fe.errors[`field.${i}.options`]} />
                    </>
                  )}
                  {f.type === "document" && (
                    <DocumentConfigEditor
                      config={f.config as DocumentConfig}
                      onChange={(c) => updFieldDiscrete(i, { config: c })}
                      onTextChange={(c) => updFieldText(i, { config: c })}
                      onBlur={() => {
                        if (draft.id) void autosave.flush();
                      }}
                    />
                  )}
                </div>
              ))}
              {draft.fields.length === 0 && (
                <p className="text-xs text-slate-400">No fields yet. Add a built-in or custom field below.</p>
              )}
            </div>

            <div className="mt-3 flex flex-wrap items-center gap-2">
              <select
                aria-label="Add built-in field"
                className="rounded-sm border border-slate-300 px-2 py-1 text-sm"
                value={addBuiltInKey}
                onChange={(e) => setAddBuiltInKey(e.target.value)}
              >
                <option value="">Add built-in field…</option>
                {availableBuiltIns.map((b) => (
                  <option key={b.key} value={b.key}>
                    {b.label}
                  </option>
                ))}
              </select>
              <button
                type="button"
                onClick={addBuiltInField}
                disabled={!addBuiltInKey}
                className="text-sm hover:underline disabled:text-slate-300 disabled:no-underline"
                style={{ color: addBuiltInKey ? brand : undefined }}
              >
                Add built-in
              </button>
              <span className="text-slate-300">·</span>
              <button type="button" onClick={addCustomField} className="text-sm hover:underline" style={{ color: brand }}>
                + add custom field
              </button>
            </div>
          </div>

          <div className="flex flex-wrap items-center gap-2 pt-2 border-t">
            {draft.id ? (
              <>
                <Button type="button" onClick={() => void doneEdit()}>
                  Done
                </Button>
                <SaveStatus status={autosave.status} error={autosave.error} onRetry={() => void autosave.retry()} />
              </>
            ) : (
              <>
                <Button type="submit">Create vessel type</Button>
                <Button
                  type="button"
                  variant="secondary"
                  onClick={() => {
                    if (!routeSlug) setDraftBoth(null);
                    nav("/console/vessel-types");
                  }}
                >
                  Cancel
                </Button>
              </>
            )}
          </div>
        </form>
      )}
      {restoreConflict && (
        <RestoreConflictDialog
          itemType="vessel type"
          fieldLabel="Link / slug"
          conflict={restoreConflict}
          onRestore={restoreVesselTypeWithSlug}
          onClose={() => setRestoreConflict(null)}
        />
      )}
    </PageShell>
  );
}
