import { useCallback, useEffect, useState } from "react";
import { patonMark, patonRecordStatus, useChartRecords } from "../nav/chartRecords";
import { ListMapSwitch } from "../nav/ListMapSwitch";
import { Link } from "react-router";
import { api } from "../auth/csrf";
import { useFlash } from "../flash/FlashProvider";
import { serverField, serverMessage } from "../lib/apiCall";
import { depthUnitOf } from "../lib/depthUnits";
import { formatMoment } from "../lib/format";
import { FieldError, fieldBorder, useFormErrors } from "../lib/formErrors";
import { useIndexUrlState, type IndexUrlConfig } from "../lib/indexUrlState";
import { localDirectory, type LocalDirectorySpec } from "../lib/localDirectory";
import { PATON_STRUCTURE_TYPES, patonIsAlertStatus, patonStatusLabel } from "../map/featureStyles";
import { useMapData } from "../map/useMapData";
import { FilterSelect } from "../ui/FilterSelect";
import { IndexPage, type IndexPageView } from "../ui/IndexPage";
import type { SortableTableColumn } from "../ui/SortableTable";
import {
  EMPTY_PATON_FORM,
  PatonFieldsGrid,
  PatonStatusBadge,
  formatPatonDistance,
  type Paton,
  type PatonFormValues,
} from "./shared";

type PatonView = "all" | "attention" | "on_station" | "unchecked" | "archived";
type PatonSort = "aidName" | "llnrOrLocalId" | "status" | "structureType" | "waterway" | "checked" | "offset" | "removed";
type PatonFilter = "structure";

const VIEWS: readonly IndexPageView<PatonView>[] = [
  { key: "all", label: "All" },
  { key: "attention", label: "Needs attention" },
  { key: "on_station", label: "On station" },
  { key: "unchecked", label: "Unchecked" },
  { key: "archived", label: "Archived" },
];

const URL_CONFIG: IndexUrlConfig<PatonView, PatonSort, PatonFilter> = {
  views: VIEWS.map((v) => v.key),
  sorts: {
    aidName: {},
    llnrOrLocalId: {},
    status: {},
    structureType: {},
    waterway: {},
    checked: { defaultDir: "desc" },
    offset: { defaultDir: "desc" },
    removed: { defaultDir: "desc" },
  },
  defaultSort: "aidName",
  filters: { structure: {} },
};

const DIRECTORY: LocalDirectorySpec<Paton, PatonView, PatonSort, PatonFilter> = {
  views: {
    all: (p) => !p.removedAt,
    attention: (p) => !p.removedAt && patonIsAlertStatus(p.latestStatus),
    on_station: (p) => !p.removedAt && p.latestStatus === "on_station",
    unchecked: (p) => !p.removedAt && p.latestStatus === "unchecked",
    archived: (p) => Boolean(p.removedAt),
  },
  filters: { structure: (p, value) => p.structureType === value },
  searchText: (p) => [p.aidName, p.llnrOrLocalId, p.waterway],
  sorts: {
    aidName: (p) => p.aidName,
    llnrOrLocalId: (p) => p.llnrOrLocalId,
    status: (p) => patonStatusLabel(p.latestStatus),
    structureType: (p) => p.structureType,
    waterway: (p) => p.waterway,
    checked: (p) => p.latestCheckedAt,
    offset: (p) => p.latestDistanceM,
    removed: (p) => p.removedAt,
  },
};

const ROW_BUTTON =
  "inline-flex min-h-9 items-center rounded-lg border border-tideline-line bg-tideline-paper px-2.5 py-1 text-xs font-medium text-tideline-abyss hover:bg-tideline-fog disabled:opacity-50";

export default function AdminPatons() {
  const flash = useFlash();
  const { data: mapData, refetch: refetchMap } = useMapData();
  const unit = depthUnitOf(mapData?.settings.depthUnit);
  const url = useIndexUrlState(URL_CONFIG);
  const archivedView = url.state.view === "archived";

  // Archived aids are in the same list. `removedAt` puts them in the Archived tab.
  const [patons, setPatons] = useState<Paton[]>([]);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [restoringId, setRestoringId] = useState<string | null>(null);

  const [showAdd, setShowAdd] = useState(false);
  const [addForm, setAddForm] = useState<PatonFormValues>(EMPTY_PATON_FORM);
  const [addLat, setAddLat] = useState("");
  const [addLng, setAddLng] = useState("");
  const [adding, setAdding] = useState(false);
  const addErrors = useFormErrors();

  const loadPatons = useCallback(async () => {
    setLoadError(null);
    const [active, archived] = await Promise.all([
      api.GET("/admin/patons"),
      api.GET("/admin/patons", { params: { query: { archived: true } } }),
    ]);
    setLoading(false);
    if (!active.data || !archived.data) {
      setLoadError(serverMessage(active.error ?? archived.error) ?? "Could not load PATONs.");
      return;
    }
    setPatons([...active.data, ...archived.data]);
  }, []);

  useEffect(() => {
    void loadPatons();
  }, [loadPatons]);

  async function handleRestorePaton(p: Paton) {
    setRestoringId(p.id);
    try {
      const { response, error } = await api.POST("/admin/patons/{id}/restore", {
        params: { path: { id: p.id } },
      });
      if (!response.ok) {
        flash.error(serverMessage(error) ?? "Could not restore PATON.");
        return;
      }
      flash.success(`Restored PATON ${p.aidName}.`);
      await loadPatons();
      void refetchMap();
    } finally {
      setRestoringId(null);
    }
  }

  async function handleCreate(e: React.FormEvent) {
    e.preventDefault();
    addErrors.clearAll();
    const lat = Number(addLat);
    const lng = Number(addLng);
    if (
      !addLat.trim() ||
      !addLng.trim() ||
      !Number.isFinite(lat) ||
      !Number.isFinite(lng) ||
      lat < -90 ||
      lat > 90 ||
      lng < -180 ||
      lng > 180
    ) {
      addErrors.setFieldError("permittedPoint", "Enter valid latitude and longitude coordinates.");
      return;
    }
    setAdding(true);
    try {
      const { data, response, error } = await api.POST("/admin/patons", {
        body: {
          ...addForm,
          permittedPoint: { type: "Point", coordinates: [lng, lat] },
        },
      });
      if (!response.ok || !data) {
        const msg = serverMessage(error) ?? "Could not create PATON.";
        const field = serverField(error);
        if (field) {
          addErrors.setFieldError(field, msg);
        }
        flash.error(msg);
        return;
      }
      setPatons((prev) => [...prev, data]);
      setAddForm(EMPTY_PATON_FORM);
      setAddLat("");
      setAddLng("");
      setShowAdd(false);
      flash.success(`Added PATON ${data.aidName}.`);
      void refetchMap();
    } finally {
      setAdding(false);
    }
  }

  const directory = localDirectory(patons, url.state, DIRECTORY);

  // The chart shows every PATON that matches, on all pages of the list.
  useChartRecords(
    loading || loadError
      ? null
      : {
          kind: "paton",
          noun: { one: "PATON", many: "PATONs" },
          indexRoute: "/console/patons",
          records: directory.matches.map((p) => ({
            id: p.id,
            label: p.aidName,
            route: archivedView ? undefined : `/console/patons/${p.id}`,
            places: [{ point: [p.permittedLng, p.permittedLat] as const }],
            detail: [p.llnrOrLocalId, p.waterway].filter(Boolean).join(" · ") || undefined,
            status: patonRecordStatus(p.latestStatus),
            mark: patonMark(p.latestStatus),
          })),
        },
  );

  const columns: SortableTableColumn<Paton>[] = [
    { key: "aidName", label: "Aid", sortable: true, locked: true, render: (p) => p.aidName },
    {
      key: "llnrOrLocalId",
      label: "LLNR or local ID",
      sortable: true,
      render: (p) => <span className="tideline-mono">{p.llnrOrLocalId || "—"}</span>,
    },
    { key: "status", label: "Status", sortable: true, render: (p) => <PatonStatusBadge status={p.latestStatus} /> },
    { key: "structureType", label: "Structure", sortable: true, render: (p) => p.structureType || "—" },
    { key: "waterway", label: "Waterway", sortable: true, render: (p) => p.waterway || "—" },
    {
      key: "checked",
      label: "Last checked",
      sortable: true,
      tabular: true,
      render: (p) => (p.latestCheckedAt ? formatMoment(p.latestCheckedAt) : "No field checks yet"),
    },
    {
      key: "offset",
      label: "Offset",
      sortable: true,
      tabular: true,
      render: (p) => (p.latestDistanceM != null ? formatPatonDistance(p.latestDistanceM, unit) : "—"),
    },
    ...(archivedView
      ? [
          {
            key: "removed",
            label: "Removed",
            sortable: true,
            tabular: true,
            render: (p: Paton) => formatMoment(p.removedAt),
          },
          {
            key: "restore",
            label: "Restore",
            render: (p: Paton) => (
              <button
                type="button"
                disabled={restoringId === p.id}
                onClick={() => void handleRestorePaton(p)}
                className={ROW_BUTTON}
              >
                {restoringId === p.id ? "Restoring…" : "Restore"}
              </button>
            ),
          },
        ]
      : [
          {
            key: "report",
            label: "Report",
            render: (p: Paton) => (
              <Link to={`/console/patons/${p.id}/cg-2554`} className="underline underline-offset-3 hover:text-tideline-abyss">
                CG-2554
              </Link>
            ),
          },
        ]),
  ];

  const structure = typeof url.state.filters.structure === "string" ? url.state.filters.structure : "";
  const structures = [...new Set([...PATON_STRUCTURE_TYPES, ...patons.map((p) => p.structureType), structure])].filter(Boolean);

  return (
    <IndexPage<Paton, PatonView>
      title="Private aids to navigation"
      subtitle="Manage CG-2554 station records and log dock or boat field checks."
      headerActions={
        <>
          <ListMapSwitch />
          <Link
            to="/console/harbor"
            className="inline-flex min-h-11 items-center rounded-lg border border-tideline-line bg-tideline-paper px-3.5 py-2 text-sm font-medium text-tideline-abyss hover:bg-tideline-fog"
          >
            Harbor map
          </Link>
        </>
      }
      primaryAction={{
        label: showAdd ? "Close form" : "Add PATON",
        onClick: () => {
          addErrors.clearAll();
          setShowAdd((v) => !v);
        },
      }}
      aboveTable={
        showAdd && (
<form onSubmit={(e) => void handleCreate(e)} className="rounded-xl border border-tideline-line bg-tideline-paper p-4 space-y-4">
        <div className="text-sm font-semibold text-tideline-abyss">New PATON station (CG-2554)</div>
        <PatonFieldsGrid
          values={addForm}
          onChange={setAddForm}
          errors={addErrors.errors}
          idPrefix="new-paton"
        />
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <label className="block text-xs font-medium text-tideline-slate" htmlFor="new-paton-lat">
            Permitted latitude (WGS84)
            <input
              id="new-paton-lat"
              type="number"
              step="any"
              placeholder="42.0500"
              className={`mt-1 w-full rounded-lg border ${fieldBorder(addErrors.errors.permittedPoint)} bg-tideline-paper px-3 py-2 text-sm text-tideline-abyss tideline-mono`}
              value={addLat}
              onChange={(e) => setAddLat(e.target.value)}
            />
          </label>
          <label className="block text-xs font-medium text-tideline-slate" htmlFor="new-paton-lng">
            Permitted longitude (WGS84)
            <input
              id="new-paton-lng"
              type="number"
              step="any"
              placeholder="-70.1800"
              className={`mt-1 w-full rounded-lg border ${fieldBorder(addErrors.errors.permittedPoint)} bg-tideline-paper px-3 py-2 text-sm text-tideline-abyss tideline-mono`}
              value={addLng}
              onChange={(e) => setAddLng(e.target.value)}
            />
          </label>
        </div>
        <FieldError msg={addErrors.errors.permittedPoint} />
        <div className="flex flex-wrap items-center gap-2">
          <button
            type="submit"
            disabled={adding}
            className="inline-flex min-h-11 items-center rounded-lg bg-tideline-magenta px-4 py-2 text-sm font-semibold text-tideline-paper hover:bg-tideline-magenta-hover disabled:opacity-50"
          >
            {adding ? "Creating…" : "Create PATON"}
          </button>
          <button
            type="button"
            onClick={() => setShowAdd(false)}
            className="inline-flex min-h-11 items-center rounded-lg border border-tideline-line bg-tideline-paper px-4 py-2 text-sm font-medium text-tideline-slate hover:bg-tideline-fog"
          >
            Cancel
          </button>
        </div>
      </form>
        )
      }
      items={directory.items}
      meta={directory.meta}
      columns={columns}
      getRowId={(p) => p.id}
      getRowLabel={(p) => p.aidName}
      getRowHref={archivedView ? undefined : (p) => `/console/patons/${p.id}`}
      views={VIEWS}
      viewsLabel="PATON views"
      onViewChange={(view) => url.setView(view)}
      searchValue={url.state.q}
      onSearchChange={(q) => url.setQuery(q)}
      searchLabel="Search PATONs"
      searchPlaceholder="Search aid name, LLNR, waterway"
      filters={
        <FilterSelect
          label="Filter by structure"
          allLabel="All structures"
          value={structure}
          onChange={(value) => url.setFilter("structure", value)}
          options={structures.map((value) => ({ value, label: value }))}
        />
      }
      onSortChange={(sort) => url.setSort(sort)}
      onPageChange={(page) => url.setPage(page)}
      loading={loading}
      error={loadError}
      onRetry={() => void loadPatons()}
      emptyMessage={
        archivedView
          ? "No archived PATONs."
          : patons.some((p) => !p.removedAt)
            ? "No PATONs match these filters."
            : "No PATONs recorded yet. Add one here or place one on the harbor map."
      }
      storageKey="patons"
    />
  );
}
