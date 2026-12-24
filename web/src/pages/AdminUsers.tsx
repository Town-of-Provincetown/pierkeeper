import { useCallback, useEffect, useMemo, useRef, useState, type FormEvent } from "react";
import { useChartRecords } from "../nav/chartRecords";
import { Link, useNavigate, useSearchParams } from "react-router";
import type { components, paths } from "@harbor/core";
import { usePageTitle } from "../usePageTitle";
import { api } from "../auth/csrf";
import { factorKindsText } from "../auth/factorKinds";
import { useAuth } from "../auth/AuthProvider";
import { useBrand } from "../auth/ui";
import { useContextSlug } from "../tenant/context";
import { useTenant } from "../tenant/TenantThemeProvider";
import { useFlash } from "../flash/FlashProvider";
import type { PersonInvoiceSelectionMeta } from "../invoice/SendSelectedInvoicesPage";
import { apiCall, serverMessage } from "../lib/apiCall";
import { createBulkSelectionHandoff, useBulkDirectorySelection } from "../lib/bulkSelection";
import { formatDay, money } from "../lib/format";
import { useFormErrors } from "../lib/formErrors";
import {
  directoryExportFilters,
  DirectoryRequestError,
  toDirectoryApiQuery,
  useAbortableDirectoryFetch,
  useIndexUrlState,
  type IndexUrlConfig,
} from "../lib/indexUrlState";
import { formatPhone } from "../lib/phone";
import { BlockPersonDialog } from "../people/BlockPersonDialog";
import { personLabel, personSubline } from "../people/display";
import NewPersonForm from "../people/NewPersonForm";
import { PersonAvatar, personPhotoUrl } from "../people/PersonAvatar";
import { StateGlyph } from "../tideline/StateGlyph";
import { Button } from "../ui/Button";
import {
  DEFAULT_DIRECTORY_PAGE_SIZE,
  IndexPage,
  type IndexPageView,
} from "../ui/IndexPage";
import { PageShell } from "../ui/PageShell";
import { RowLink } from "../ui/RowLink";
import type { SortableTableColumn } from "../ui/SortableTable";
import {
  buildDefaultColumnPreferences,
  readColumnPreferences,
  readDensityPreference,
  readServerTablePreferences,
  resetServerTablePreference,
  saveServerTablePreference,
  type ColumnPreferenceDescriptor,
  type TableColumnPreferences,
  type TableDensity,
  type TablePreferencePayload,
} from "../ui/tablePreferences";
import { TextField } from "../ui/TextField";

type AdminUser = components["schemas"]["AdminUser"];
type RoleInfo = components["schemas"]["RoleInfo"];
type PeopleDirectoryItem = components["schemas"]["PeopleDirectoryItem"];
type PeopleDirectoryPage = components["schemas"]["PeopleDirectoryPage"];

type RoleFilter = "all" | "admin" | "user";
const ROLE_FILTERS: { value: RoleFilter; label: string }[] = [
  { value: "all", label: "All" },
  { value: "admin", label: "Admins" },
  { value: "user", label: "Customers" },
];

type PeopleViewKey = "all" | "holders" | "waiting" | "balance_due" | "no_account" | "organizations";
type PeopleSortKey = "name" | "vessels" | "balance" | "customerSince";
type PeopleFilterKey = "holds" | "account" | "kind" | "residency";

const PEOPLE_LIST_KEY = "people";

const PEOPLE_URL_CONFIG: IndexUrlConfig<PeopleViewKey, PeopleSortKey, PeopleFilterKey> = {
  views: ["all", "holders", "waiting", "balance_due", "no_account", "organizations"],
  defaultView: "all",
  sorts: {
    name: { defaultDir: "asc" },
    vessels: { defaultDir: "desc" },
    balance: { defaultDir: "desc" },
    customerSince: { defaultDir: "desc" },
  },
  defaultSort: "name",
  defaultDir: "asc",
  filters: {
    holds: { values: ["any", "active_permit", "waitlisted", "none"] },
    account: { values: ["active", "deactivated", "no_account", "staff"] },
    kind: { values: ["individual", "organization"] },
    residency: { values: ["resident", "non_resident", "taxpayer", "non_taxpayer", "unknown"] },
  },
};

const PEOPLE_VIEWS: readonly IndexPageView<PeopleViewKey>[] = [
  { key: "all", label: "All" },
  { key: "holders", label: "Holders" },
  { key: "waiting", label: "Waiting" },
  { key: "balance_due", label: "Balance due" },
  { key: "no_account", label: "No account" },
  { key: "organizations", label: "Organizations" },
];

const PEOPLE_COLUMN_DESCRIPTORS: readonly ColumnPreferenceDescriptor[] = [
  { key: "name", locked: true, defaultVisible: true },
  { key: "residency", locked: false, defaultVisible: true },
  { key: "contact", locked: false, defaultVisible: true },
  { key: "holds", locked: false, defaultVisible: true },
  { key: "vessels", locked: false, defaultVisible: true },
  { key: "balance", locked: false, defaultVisible: true },
  { key: "account", locked: false, defaultVisible: true },
  { key: "twoFactor", locked: false, defaultVisible: true },
  { key: "customerSince", locked: false, defaultVisible: false },
  { key: "mailingAddress", locked: false, defaultVisible: false },
  { key: "preferredContact", locked: false, defaultVisible: false },
  { key: "actions", locked: false, defaultVisible: true },
];

const EMAIL_RE = /^[^\s@]+@[^\s@]+\.[^\s@]+$/;
const SLUG_RE = /^[a-z0-9]+(?:-[a-z0-9]+)*$/;

const SELECT_FILTER_CLASS =
  "min-h-10 rounded-lg border border-tideline-line bg-tideline-paper px-2.5 py-1.5 text-sm text-tideline-abyss focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta";

function formatCustomerSince(iso?: string | null): string {
  if (!iso || !/^\d{4}-\d{2}-\d{2}/.test(iso)) return "—";
  return formatDay(iso.slice(0, 10)) || "—";
}

function formatContactSummary(p: PeopleDirectoryItem): string {
  const formattedPhone = p.phone ? formatPhone(p.phone) : "";
  return [p.email, formattedPhone].filter(Boolean).join(" · ");
}

function formatBalanceCell(p: PeopleDirectoryItem): { text: string; tone: "due" | "zero" | "none" } {
  if (p.balanceCents > 0) return { text: money(p.balanceCents), tone: "due" };
  if (p.hasBillingHistory) return { text: "$0.00", tone: "zero" };
  return { text: "—", tone: "none" };
}

function AccountStatusBadges({ person }: { person: PeopleDirectoryItem }) {
  return (
    <span className="inline-flex items-center gap-1.5 whitespace-nowrap">
      {person.status === "active" ? (
        <span className="inline-flex items-center rounded-full border border-tideline-line bg-tideline-fog px-2 py-0.5 text-xs font-medium text-tideline-abyss">
          <StateGlyph state="held" label="Active" size="sm" className="text-tideline-abyss!" />
        </span>
      ) : (
        <span className="inline-flex items-center rounded-full border border-tideline-magenta bg-tideline-paper px-2 py-0.5 text-xs font-semibold text-tideline-magenta">
          <StateGlyph state="lapses_soon" label="Blocked" size="sm" />
        </span>
      )}
      {!person.hasAccount ? (
        <span className="inline-flex items-center rounded-full border border-tideline-line bg-tideline-paper px-2 py-0.5 text-xs font-medium text-tideline-abyss">
          <StateGlyph state="open" label="no sign-in yet" size="sm" className="text-tideline-abyss!" />
        </span>
      ) : person.email && !person.emailVerified ? (
        <span className="inline-flex items-center rounded-full border border-tideline-line bg-tideline-shoal/50 px-2 py-0.5 text-xs font-medium text-tideline-abyss">
          <StateGlyph state="in_grace" label="unverified" size="sm" className="text-tideline-abyss!" />
        </span>
      ) : null}
      {person.role === "admin" && (
        <span className="inline-flex items-center rounded-full border border-tideline-line bg-tideline-shoal/40 px-2 py-0.5 text-xs font-medium text-tideline-abyss">
          Staff
        </span>
      )}
    </span>
  );
}

function PlatformAdminUsers() {
  usePageTitle("People");
  const { me } = useAuth();
  const brand = useBrand();
  const flash = useFlash();
  const fe = useFormErrors();
  const [tenantSlug, setTenantSlug] = useState("");
  const [admins, setAdmins] = useState<AdminUser[]>([]);
  const [email, setEmail] = useState("");
  const [role, setRole] = useState<RoleFilter>("all");
  const [roles, setRoles] = useState<RoleInfo[]>([]);
  const [blocking, setBlocking] = useState<{ id: string; name: string } | null>(null);

  const load = useCallback(async () => {
    const { data } = await api.GET("/admin/users", {
      params: { query: { role, tenantSlug } },
    });
    setAdmins(((data as AdminUser[]) ?? []).slice());
  }, [tenantSlug, role]);

  useEffect(() => {
    void api.GET("/admin/roles").then(({ data }) => setRoles(data ?? []));
  }, []);

  const roleLabel = (key: string) => roles.find((r) => r.key === key)?.label ?? key;

  async function changeRole(u: AdminUser, next: string) {
    await apiCall(
      () => api.PUT("/admin/users/{id}/role", { params: { path: { id: u.id } }, body: { role: next } }),
      { flash, success: `${u.email || personLabel(u)} is now ${roleLabel(next)}.`, onSuccess: () => void load() },
    );
  }

  async function create(e: FormEvent) {
    e.preventDefault();
    fe.clearAll();
    const errs: Record<string, string> = {};
    const trimmedEmail = email.trim();
    const trimmedSlug = tenantSlug.trim();
    if (!trimmedEmail) errs.email = "Email is required.";
    else if (!EMAIL_RE.test(trimmedEmail)) errs.email = "Enter a valid email address.";
    if (!trimmedSlug) errs.tenantSlug = "Municipality slug is required.";
    else if (!SLUG_RE.test(trimmedSlug)) errs.tenantSlug = "Use lowercase letters, numbers, and hyphens.";

    if (Object.keys(errs).length > 0) {
      for (const [k, v] of Object.entries(errs)) fe.setFieldError(k, v);
      flash.error("Please fix the highlighted fields.");
      const firstKey = ["tenantSlug", "email"].find((k) => k in errs);
      if (firstKey) {
        const el = document.getElementById(`au-${firstKey}`);
        el?.scrollIntoView({ block: "center" });
        el?.focus();
      }
      return;
    }

    await apiCall(
      () => api.POST("/admin/users", { body: { email: trimmedEmail, tenantSlug: trimmedSlug } }),
      {
        flash,
        success: "Admin created — a set-password link was emailed.",
        onSuccess: () => {
          setEmail("");
          void load();
        },
        onError: (status) => {
          if (status === 409) {
            fe.setFieldError("email", "That person already has admin access here.");
            const el = document.getElementById("au-email");
            el?.scrollIntoView({ block: "center" });
            el?.focus();
            return true;
          }
          return false;
        },
      },
    );
  }

  async function deactivate(id: string) {
    await apiCall(
      () => api.POST("/admin/users/{id}/deactivate", { params: { path: { id } } }),
      { flash, success: "Blocked in your towns.", onSuccess: () => void load() },
    );
  }

  return (
    <PageShell title="People">
      <div className="mb-4 flex gap-2 items-end">
        <div className="flex-1">
          <TextField
            label="Municipality (tenant slug)"
            id="au-tenantSlug"
            value={tenantSlug}
            onChange={(e) => { fe.clearField("tenantSlug"); setTenantSlug(e.target.value); }}
            placeholder="ptown"
            error={fe.errors.tenantSlug}
          />
        </div>
        <Button onClick={() => void load()} className="mb-4">Load</Button>
      </div>

      <h2 className="mb-2 text-base font-semibold text-slate-800">Add an admin</h2>
      <form onSubmit={create} className="mb-6 flex gap-2 items-end">
        <div className="flex-1">
          <TextField
            label="New admin email"
            id="au-email"
            inputMode="email"
            value={email}
            onChange={(e) => { fe.clearField("email"); setEmail(e.target.value); }}
            error={fe.errors.email}
          />
        </div>
        <Button className="mb-4">Add admin</Button>
      </form>

      <div className="mb-4 inline-flex rounded-lg border bg-white p-0.5 text-sm">
        {ROLE_FILTERS.map((f) => (
          <button
            key={f.value}
            type="button"
            onClick={() => setRole(f.value)}
            aria-pressed={role === f.value}
            className={`rounded-md px-3 py-1.5 font-medium ${
              role === f.value ? "bg-slate-800 text-white" : "text-slate-600 hover:bg-slate-100"
            }`}
          >
            {f.label}
          </button>
        ))}
      </div>

      <ul className="divide-y rounded-xl border bg-white">
        {admins.map((a) => (
          <RowLink
            key={a.id}
            to={`/console/users/${a.id}`}
            actions={
              <div className="flex items-center gap-3">
                {roles.length > 0 && (
                  <select
                    aria-label={`Role for ${a.email || personLabel(a)}`}
                    value={a.role}
                    disabled={a.id === me?.id}
                    title={a.id === me?.id ? "You cannot change your own role." : undefined}
                    onChange={(e) => void changeRole(a, e.target.value)}
                    className="rounded-md border border-slate-300 bg-white px-2 py-1 text-sm disabled:text-slate-400"
                  >
                    {roles.map((r) => (
                      <option key={r.key} value={r.key}>
                        {r.label}
                      </option>
                    ))}
                  </select>
                )}
                {a.status === "active" && (
                  <button
                    type="button"
                    onClick={() => setBlocking({ id: a.id, name: personLabel(a) })}
                    className="text-sm text-red-600 hover:underline"
                  >
                    Block in my towns
                  </button>
                )}
              </div>
            }
          >
            <div className="flex items-center gap-3">
              <PersonAvatar name={personLabel(a)} photoUrl={personPhotoUrl("admin", a.id, a.photoUpdatedAt)} brand={brand} size="md" />
              <div className="min-w-0">
                <div className="truncate font-medium text-slate-800">{personLabel(a)}</div>
                {personSubline(a) && <div className="truncate text-sm text-slate-500">{personSubline(a)}</div>}
                <div className="text-xs text-slate-400">
                  {roleLabel(a.role)}
                  {" · "}
                  {(a.vesselCount ?? 0)} vessel{(a.vesselCount ?? 0) === 1 ? "" : "s"}
                  {" · "}
                  {a.status}
                  {!a.email ? " · no sign-in yet" : a.emailVerified ? " · verified" : " · unverified"}
                  {" · "}
                  {factorKindsText(a.twoFactorKinds)}
                </div>
              </div>
            </div>
          </RowLink>
        ))}
        {admins.length === 0 && <li className="px-4 py-3 text-slate-400 text-sm">No users to show.</li>}
      </ul>
      {blocking && (
        <BlockPersonDialog
          name={blocking.name}
          onClose={() => setBlocking(null)}
          onConfirm={() => { const id = blocking.id; setBlocking(null); void deactivate(id); }}
        />
      )}
    </PageShell>
  );
}

function TenantPeopleDirectory() {
  usePageTitle("People");
  const { me } = useAuth();
  const brand = useBrand();
  const flash = useFlash();
  const fe = useFormErrors();
  const navigate = useNavigate();
  const slug = useContextSlug();
  const urlState = useIndexUrlState(PEOPLE_URL_CONFIG);
  const selection = useBulkDirectorySelection<PersonInvoiceSelectionMeta>("people");
  const hasRestoredSelectionRef = useRef(selection.hasRestoredSelection);
  hasRestoredSelectionRef.current = selection.hasRestoredSelection;
  const [searchParams] = useSearchParams();
  const [searchInput, setSearchInput] = useState(urlState.state.q);
  const [email, setEmail] = useState("");
  const [roles, setRoles] = useState<RoleInfo[]>([]);
  const [adding, setAdding] = useState(() => window.matchMedia?.("(min-width: 640px)").matches ?? true);
  const [blocking, setBlocking] = useState<{ id: string; name: string } | null>(null);
  const [busyPersonId, setBusyPersonId] = useState<string | null>(null);

  // #190 table preferences state
  const prefSeq = useRef(0);
  const [serverPrefs, setServerPrefs] = useState<TablePreferencePayload | null>(null);
  const [prefsError, setPrefsError] = useState<string | null>(null);
  const latestPrefsRef = useRef<TablePreferencePayload | null>(null);
  const retryPrefRef = useRef<(() => Promise<void>) | null>(null);
  const currentColumnsRef = useRef<TableColumnPreferences>(
    readColumnPreferences(PEOPLE_LIST_KEY, PEOPLE_COLUMN_DESCRIPTORS),
  );
  const currentDensityRef = useRef<TableDensity>(
    readDensityPreference(PEOPLE_LIST_KEY, "comfortable"),
  );
  const currentActiveViewRef = useRef<PeopleViewKey>(urlState.state.view);
  const initialHasCriteriaRef = useRef(
    searchParams.has("view") ||
      searchParams.has("q") ||
      searchParams.has("holds") ||
      searchParams.has("account") ||
      searchParams.has("kind") ||
      searchParams.has("residency") ||
      searchParams.has("page"),
  );
  const paramsRef = useRef(searchParams);
  paramsRef.current = searchParams;
  const userTouchedViewRef = useRef(false);
  const userEditedColumnsRef = useRef(false);
  const userEditedDensityRef = useRef(false);
  currentActiveViewRef.current = urlState.state.view;

  useEffect(() => {
    setSearchInput(urlState.state.q);
  }, [urlState.state.q]);

  useEffect(() => {
    void api.GET("/admin/roles").then(({ data }) => setRoles(data ?? []));
  }, []);

  const setViewRef = useRef(urlState.setView);
  setViewRef.current = urlState.setView;

  const loadPreferences = useCallback(async () => {
    const seq = ++prefSeq.current;
    try {
      const items = await readServerTablePreferences();
      if (seq !== prefSeq.current) return;
      setPrefsError(null);
      if (retryPrefRef.current === loadPreferences) {
        retryPrefRef.current = null;
      }
      const match = items.find((item) => item.listKey === PEOPLE_LIST_KEY && item.schemaVersion === 1);
      if (!match) return;
      if (userEditedColumnsRef.current || userEditedDensityRef.current || userTouchedViewRef.current) {
        return;
      }
      const payload: TablePreferencePayload = {
        schemaVersion: 1,
        columns: match.columns,
        density: match.density,
        ...(match.activeView ? { activeView: match.activeView } : {}),
        ...(match.savedViews ? { savedViews: match.savedViews } : {}),
      };
      latestPrefsRef.current = payload;
      currentColumnsRef.current = payload.columns;
      currentDensityRef.current = payload.density;
      setServerPrefs(payload);

      if (
        !initialHasCriteriaRef.current &&
        !paramsRef.current.has("view") &&
        !userTouchedViewRef.current &&
        !hasRestoredSelectionRef.current &&
        payload.activeView &&
        payload.activeView !== "all" &&
        PEOPLE_VIEWS.some((v) => v.key === payload.activeView)
      ) {
        const nextView = payload.activeView as PeopleViewKey;
        currentActiveViewRef.current = nextView;
        setViewRef.current(nextView, { replace: true });
      }
    } catch (err) {
      if (seq !== prefSeq.current) return;
      const message =
        err instanceof Error && err.message.trim()
          ? err.message
          : "Could not load table preferences.";
      setPrefsError(message);
      retryPrefRef.current = loadPreferences;
    }
  }, []);

  useEffect(() => {
    void loadPreferences();
  }, [loadPreferences]);

  function buildPreferencePayload(overrides: Partial<TablePreferencePayload>): TablePreferencePayload {
    return {
      schemaVersion: 1,
      columns: overrides.columns ?? currentColumnsRef.current,
      density: overrides.density ?? currentDensityRef.current,
      activeView: overrides.activeView ?? currentActiveViewRef.current,
      ...(latestPrefsRef.current?.savedViews ? { savedViews: latestPrefsRef.current.savedViews } : {}),
    };
  }

  async function persistToolbarPreference(payload: TablePreferencePayload, seq = ++prefSeq.current) {
    try {
      const saved = await saveServerTablePreference(PEOPLE_LIST_KEY, payload);
      if (seq !== prefSeq.current) return;
      latestPrefsRef.current = {
        schemaVersion: saved.schemaVersion,
        columns: saved.columns,
        density: saved.density,
        ...(saved.activeView ? { activeView: saved.activeView } : {}),
        ...(saved.savedViews ? { savedViews: saved.savedViews } : {}),
      };
      setPrefsError(null);
      retryPrefRef.current = null;
    } catch (err) {
      if (seq !== prefSeq.current) return;
      const message =
        err instanceof Error && err.message.trim()
          ? err.message
          : "Could not save table preferences.";
      setPrefsError(message);
      retryPrefRef.current = () => persistToolbarPreference(payload);
    }
  }

  async function handleColumnsSave(nextColumns: TableColumnPreferences) {
    const seq = ++prefSeq.current;
    userEditedColumnsRef.current = true;
    currentColumnsRef.current = nextColumns;
    const payload = buildPreferencePayload({ columns: nextColumns });
    latestPrefsRef.current = payload;
    setServerPrefs(payload);
    const saved = await saveServerTablePreference(PEOPLE_LIST_KEY, payload);
    if (seq !== prefSeq.current) return;
    latestPrefsRef.current = {
      schemaVersion: saved.schemaVersion,
      columns: saved.columns,
      density: saved.density,
      ...(saved.activeView ? { activeView: saved.activeView } : {}),
      ...(saved.savedViews ? { savedViews: saved.savedViews } : {}),
    };
    setPrefsError(null);
  }

  async function handleColumnsReset() {
    const seq = ++prefSeq.current;
    userEditedColumnsRef.current = true;
    currentColumnsRef.current = buildDefaultColumnPreferences(PEOPLE_COLUMN_DESCRIPTORS);
    await resetServerTablePreference(PEOPLE_LIST_KEY);
    if (seq !== prefSeq.current) return;
    latestPrefsRef.current = null;
    setServerPrefs(null);
    setPrefsError(null);
  }

  function handleDensityChange(nextDensity: TableDensity) {
    const seq = ++prefSeq.current;
    userEditedDensityRef.current = true;
    currentDensityRef.current = nextDensity;
    const payload = buildPreferencePayload({ density: nextDensity });
    latestPrefsRef.current = payload;
    setServerPrefs(payload);
    void persistToolbarPreference(payload, seq);
  }

  function handleViewChange(nextView: PeopleViewKey) {
    const seq = ++prefSeq.current;
    userTouchedViewRef.current = true;
    currentActiveViewRef.current = nextView;
    urlState.setView(nextView);
    const payload = buildPreferencePayload({ activeView: nextView });
    latestPrefsRef.current = payload;
    setServerPrefs(payload);
    void persistToolbarPreference(payload, seq);
  }

  const apiQuery = useMemo(
    () => toDirectoryApiQuery(urlState.state, { pageSize: DEFAULT_DIRECTORY_PAGE_SIZE }),
    [urlState.state],
  );

  const { data, loading, error, forbidden, retry, reload } = useAbortableDirectoryFetch<
    Record<string, string | number | string[]>,
    PeopleDirectoryPage
  >(
    async (queryObj, signal) => {
      const res = await api.GET("/admin/people/directory", {
        params: {
          query: queryObj as paths["/admin/people/directory"]["get"]["parameters"]["query"],
        },
        signal,
      });
      if (!res.response.ok || !res.data) {
        const msg = serverMessage(res.error) ?? "Could not load people directory.";
        throw new DirectoryRequestError(msg, res.response.status);
      }
      return res.data;
    },
    apiQuery,
    { fallbackErrorMessage: "Could not load people directory." },
  );

  // The chart shows the people on this page of the list, at the moorings that they hold.
  useChartRecords(
    data
      ? {
          kind: "person",
          noun: { one: "person", many: "people" },
          indexRoute: "/console/users",
          matching: data.meta.total,
          records: data.items.map((p) => ({
            id: p.id,
            label: personLabel(p),
            route: `/console/users/${p.id}`,
            places: p.holds.flatMap((h) => (h.mooringId ? [{ mooringId: h.mooringId }] : [])),
            detail: p.holds.map((h) => h.locationLabel).filter(Boolean).join(" · ") || undefined,
          })),
        }
      : null,
  );

  useEffect(() => {
    const items = data?.items;
    if (!items || items.length === 0) return;
    selection.rememberRows(
      items,
      (p) => p.id,
      (p) => ({
        label: personLabel(p),
        email: p.email || null,
      }),
    );
  }, [data?.items, selection.rememberRows]);

  const handleSendInvoices = useCallback(
    (ids: readonly string[]) => {
      if (ids.length === 0) return;
      const { locationState } = createBulkSelectionHandoff<PersonInvoiceSelectionMeta>({
        tenantSlug: slug,
        directory: "people",
        action: "send_invoices",
        selectedRowIds: ids,
        metaByRowId: selection.getSelectedMeta(ids),
        returnTo: urlState.returnTo,
        fallbackReturnTo: "/console/users",
      });
      navigate("/console/invoices/send-selected", { state: locationState });
    },
    [navigate, selection.getSelectedMeta, slug, urlState.returnTo],
  );

  const roleLabel = useCallback(
    (key: string) => roles.find((r) => r.key === key)?.label ?? key,
    [roles],
  );

  const changeRole = useCallback(
    async (p: PeopleDirectoryItem, next: string) => {
      setBusyPersonId(p.id);
      await apiCall(
        () => api.PUT("/admin/users/{id}/role", { params: { path: { id: p.id } }, body: { role: next } }),
        {
          flash,
          success: `${p.email || personLabel(p)} is now ${roleLabel(next)}.`,
          onSuccess: () => reload(),
        },
      );
      setBusyPersonId(null);
    },
    [flash, roleLabel, reload],
  );

  const deactivate = useCallback(
    async (id: string) => {
      setBusyPersonId(id);
      await apiCall(
        () => api.POST("/admin/users/{id}/deactivate", { params: { path: { id } } }),
        {
          flash,
          success: "Blocked in your towns.",
          onSuccess: () => reload(),
        },
      );
      setBusyPersonId(null);
    },
    [flash, reload],
  );

  const reactivate = useCallback(
    async (id: string) => {
      setBusyPersonId(id);
      await apiCall(
        () => api.POST("/admin/users/{id}/reactivate", { params: { path: { id } } }),
        {
          flash,
          success: "Unblocked.",
          onSuccess: () => reload(),
        },
      );
      setBusyPersonId(null);
    },
    [flash, reload],
  );

  function personAdded() {
    setAdding(false);
    reload();
  }

  async function createAdmin(e: FormEvent) {
    e.preventDefault();
    fe.clearAll();
    const errs: Record<string, string> = {};
    const trimmedEmail = email.trim();
    if (!trimmedEmail) errs.email = "Email is required.";
    else if (!EMAIL_RE.test(trimmedEmail)) errs.email = "Enter a valid email address.";

    if (Object.keys(errs).length > 0) {
      for (const [k, v] of Object.entries(errs)) fe.setFieldError(k, v);
      flash.error("Please fix the highlighted fields.");
      const el = document.getElementById("au-email");
      el?.scrollIntoView({ block: "center" });
      el?.focus();
      return;
    }

    await apiCall(
      () => api.POST("/admin/users", { body: { email: trimmedEmail } }),
      {
        flash,
        success: "Admin created — a set-password link was emailed.",
        onSuccess: () => {
          setEmail("");
          reload();
        },
        onError: (status) => {
          if (status === 409) {
            fe.setFieldError("email", "That person already has admin access here.");
            const el = document.getElementById("au-email");
            el?.scrollIntoView({ block: "center" });
            el?.focus();
            return true;
          }
          return false;
        },
      },
    );
  }

  const columns = useMemo<SortableTableColumn<PeopleDirectoryItem>[]>(
    () => [
      {
        key: "name",
        label: "Name",
        locked: true,
        sortable: true,
        minWidth: "13rem",
        render: (p) => (
          <span className="inline-flex max-w-full items-center gap-2.5">
            <PersonAvatar
              name={personLabel(p)}
              photoUrl={personPhotoUrl("admin", p.id, p.photoUpdatedAt)}
              brand={brand}
              size="sm"
            />
            <span className="min-w-0 truncate">{personLabel(p)}</span>
          </span>
        ),
      },
      {
        key: "residency",
        label: "Residency",
        sortable: false,
        minWidth: "8.5rem",
        render: () => (
          <span className="text-tideline-muted" title="Residency tracking is schema pending">
            — · Schema pending
          </span>
        ),
      },
      {
        key: "contact",
        label: "Contact",
        sortable: false,
        minWidth: "13rem",
        render: (p) => {
          const text = formatContactSummary(p);
          return text ? (
            <span className="tideline-mono block max-w-[16rem] truncate text-tideline-abyss" title={text}>
              {text}
            </span>
          ) : (
            <span className="text-tideline-muted">—</span>
          );
        },
      },
      {
        key: "holds",
        label: "Holds",
        sortable: false,
        minWidth: "10rem",
        render: (p) => {
          if (!p.holds || p.holds.length === 0) {
            return <span className="text-tideline-muted">—</span>;
          }
          return (
            <span className="inline-flex max-w-[14rem] items-center gap-1.5 overflow-hidden whitespace-nowrap">
              {p.holds.slice(0, 2).map((h) => (
                <Link
                  key={`${h.kind}-${h.id}`}
                  to={urlState.getDetailHref(h.href)}
                  title={`${h.permitTypeName}${h.locationLabel ? ` · ${h.locationLabel}` : ""}`}
                  className={`inline-flex items-center rounded-full border px-2 py-0.5 text-xs font-medium tideline-mono hover:underline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta ${
                    h.kind === "offered"
                      ? "border-tideline-magenta/50 bg-tideline-paper text-tideline-magenta"
                      : "border-tideline-line bg-tideline-fog text-tideline-abyss"
                  }`}
                >
                  {h.label}
                </Link>
              ))}
              {p.holds.length > 2 && (
                <span className="tideline-tabular text-xs text-tideline-muted">+{p.holds.length - 2}</span>
              )}
            </span>
          );
        },
      },
      {
        key: "vessels",
        label: "Vessels",
        sortable: true,
        initialSortDirection: "desc",
        align: "right",
        tabular: true,
        minWidth: "6.5rem",
        render: (p) => (
          <span className="text-tideline-abyss">
            {p.vesselCount} vessel{p.vesselCount === 1 ? "" : "s"}
          </span>
        ),
      },
      {
        key: "balance",
        label: "Balance",
        sortable: true,
        initialSortDirection: "desc",
        align: "right",
        tabular: true,
        minWidth: "6.5rem",
        render: (p) => {
          const bal = formatBalanceCell(p);
          if (bal.tone === "due") {
            return <span className="font-semibold text-tideline-magenta">{bal.text}</span>;
          }
          if (bal.tone === "zero") {
            return <span className="text-tideline-abyss">{bal.text}</span>;
          }
          return <span className="text-tideline-muted">{bal.text}</span>;
        },
      },
      {
        key: "account",
        label: "Account",
        sortable: false,
        minWidth: "11rem",
        render: (p) => <AccountStatusBadges person={p} />,
      },
      {
        key: "twoFactor",
        label: "Sign-in",
        sortable: false,
        minWidth: "11rem",
        render: (p) => (
          <span className="text-xs text-tideline-slate">{factorKindsText(p.twoFactorKinds)}</span>
        ),
      },
      {
        key: "customerSince",
        label: "Customer since",
        sortable: true,
        initialSortDirection: "desc",
        defaultVisible: false,
        tabular: true,
        minWidth: "8.5rem",
        render: (p) => formatCustomerSince(p.customerSince),
      },
      {
        key: "mailingAddress",
        label: "Mailing address",
        sortable: false,
        defaultVisible: false,
        minWidth: "14rem",
        render: (p) =>
          p.mailingAddress ? (
            <span className="block max-w-[18rem] truncate text-tideline-abyss" title={p.mailingAddress}>
              {p.mailingAddress}
            </span>
          ) : (
            <span className="text-tideline-muted">—</span>
          ),
      },
      {
        key: "preferredContact",
        label: "Preferred contact",
        sortable: false,
        defaultVisible: false,
        minWidth: "10rem",
        render: () => (
          <span className="text-tideline-muted" title="Preferred contact is schema pending">
            — · Schema pending
          </span>
        ),
      },
      {
        key: "actions",
        label: "Actions",
        sortable: false,
        minWidth: "13rem",
        render: (p) => (
          <div className="inline-flex items-center gap-2.5">
            {roles.length > 0 && (
              <select
                aria-label={`Role for ${p.email || personLabel(p)}`}
                value={p.role}
                disabled={p.id === me?.id || busyPersonId === p.id}
                title={p.id === me?.id ? "You cannot change your own role." : undefined}
                onChange={(e) => void changeRole(p, e.target.value)}
                className="rounded-md border border-tideline-line bg-tideline-paper px-2 py-1 text-xs font-medium text-tideline-abyss disabled:text-tideline-muted focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta"
              >
                {roles.map((r) => (
                  <option key={r.key} value={r.key}>
                    {r.label}
                  </option>
                ))}
              </select>
            )}
            {p.status === "active" ? (
              <button
                type="button"
                disabled={busyPersonId === p.id}
                onClick={() => setBlocking({ id: p.id, name: personLabel(p) })}
                className="text-xs font-medium text-tideline-magenta hover:underline disabled:opacity-50 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta"
              >
                Block in my towns
              </button>
            ) : (
              <button
                type="button"
                disabled={busyPersonId === p.id}
                onClick={() => void reactivate(p.id)}
                className="text-xs font-medium text-tideline-abyss underline hover:text-tideline-magenta disabled:opacity-50 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta"
              >
                Unblock
              </button>
            )}
          </div>
        ),
      },
    ],
    [brand, roles, me?.id, busyPersonId, changeRole, reactivate, urlState],
  );

  const schemaPendingBanner =
    urlState.state.view === "organizations" ||
    urlState.state.filters.kind === "organization" ||
    (urlState.state.filters.residency && urlState.state.filters.residency !== "unknown");

  const emptyMessage =
    urlState.state.view === "organizations"
      ? "Organizations are schema pending (#168). No organization records exist yet."
      : urlState.state.filters.kind === "organization"
        ? "Organizations are schema pending (#168). No organization records match."
        : urlState.state.filters.residency && urlState.state.filters.residency !== "unknown"
          ? "Verified residency tracking is schema pending. No people match this residency filter."
          : urlState.state.q.trim()
            ? "No people match this search."
            : "No people match this view.";

  const aboveTable = (
    <div className="space-y-4">
      <section className="space-y-2">
        {adding && (
          <div>
            <h2 className="mb-2 text-base font-semibold text-tideline-abyss">New person</h2>
            <NewPersonForm onCreated={personAdded} onCancel={() => setAdding(false)} />
          </div>
        )}
      </section>

      <section
        aria-label="Add an admin"
        className="rounded-xl border border-tideline-line bg-tideline-paper p-4"
      >
        <h2 className="mb-2 text-base font-semibold text-tideline-abyss">Add an admin</h2>
        <form onSubmit={createAdmin} className="flex flex-wrap items-end gap-2">
          <div className="min-w-56 flex-1">
            <TextField
              label="New admin email"
              id="au-email"
              inputMode="email"
              value={email}
              onChange={(e) => {
                fe.clearField("email");
                setEmail(e.target.value);
              }}
              error={fe.errors.email}
            />
          </div>
          <Button className="mb-4 min-h-11 bg-tideline-abyss text-white hover:bg-tideline-abyss/90">
            Add admin
          </Button>
        </form>
      </section>

      {schemaPendingBanner && (
        <div
          role="note"
          className="rounded-xl border border-tideline-line bg-tideline-fog px-4 py-2.5 text-xs text-tideline-slate"
        >
          Organizations (#168) and verified Residency status are <strong className="font-semibold text-tideline-abyss">Schema pending</strong> — no placeholder records are fabricated.
        </div>
      )}
    </div>
  );

  return (
    <>
      <IndexPage<PeopleDirectoryItem, PeopleViewKey>
        title="People"
        pageTitle={false}
        subtitle="Harbor customers, permit holders, waitlisted applicants, and staff."
        storageKey={PEOPLE_LIST_KEY}
        exportCsv={{
          path: "/admin/people/directory/export",
          noun: { one: "person", many: "people" },
          filters: directoryExportFilters(urlState.state),
        }}
        onChart
        primaryAction={
          !adding
            ? {
                label: "New person",
                onClick: () => setAdding(true),
              }
            : undefined
        }
        aboveTable={aboveTable}
        items={data?.items ?? []}
        meta={data?.meta ?? null}
        columns={columns}
        getRowId={(p) => p.id}
        getRowLabel={(p) => personLabel(p)}
        getRowHref={(p) => urlState.getDetailHref(`/console/users/${p.id}`)}
        selectable
        selectedIds={selection.selectedIds}
        onSelectionChange={selection.setSelectedIds}
        bulkActions={(ids) => (
          <button
            type="button"
            onClick={() => handleSendInvoices(ids)}
            className="inline-flex min-h-9 items-center justify-center rounded-lg bg-tideline-paper px-3 py-1.5 text-xs font-semibold text-tideline-abyss transition-colors hover:bg-tideline-fog focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-white motion-reduce:transition-none"
          >
            Send invoices
          </button>
        )}
        views={PEOPLE_VIEWS}
        activeView={urlState.state.view}
        onViewChange={handleViewChange}
        searchValue={searchInput}
        onSearchChange={(next) => {
          setSearchInput(next);
          urlState.setQuery(next);
        }}
        searchLabel="Search people"
        searchPlaceholder="Search name, email, or phone"
        filters={
          <>
            <label>
              <span className="sr-only">Holds filter</span>
              <select
                aria-label="Holds filter"
                value={(urlState.state.filters.holds as string | undefined) ?? ""}
                onChange={(e) => urlState.setFilter("holds", e.target.value || null)}
                className={SELECT_FILTER_CLASS}
              >
                <option value="">All holds</option>
                <option value="any">Any hold</option>
                <option value="active_permit">Active permit</option>
                <option value="waitlisted">Waitlisted</option>
                <option value="none">No holds</option>
              </select>
            </label>
            <label>
              <span className="sr-only">Account filter</span>
              <select
                aria-label="Account filter"
                value={(urlState.state.filters.account as string | undefined) ?? ""}
                onChange={(e) => urlState.setFilter("account", e.target.value || null)}
                className={SELECT_FILTER_CLASS}
              >
                <option value="">All accounts</option>
                <option value="active">Active</option>
                <option value="deactivated">Deactivated</option>
                <option value="no_account">No account</option>
                <option value="staff">Staff</option>
              </select>
            </label>
            <label>
              <span className="sr-only">Kind filter</span>
              <select
                aria-label="Kind filter"
                value={(urlState.state.filters.kind as string | undefined) ?? ""}
                onChange={(e) => urlState.setFilter("kind", e.target.value || null)}
                className={SELECT_FILTER_CLASS}
              >
                <option value="">All kinds</option>
                <option value="individual">Individual</option>
                <option value="organization">Organization (Schema pending)</option>
              </select>
            </label>
            <label>
              <span className="sr-only">Residency filter</span>
              <select
                aria-label="Residency filter"
                value={(urlState.state.filters.residency as string | undefined) ?? ""}
                onChange={(e) => urlState.setFilter("residency", e.target.value || null)}
                className={SELECT_FILTER_CLASS}
              >
                <option value="">Residency (Schema pending)</option>
                <option value="unknown">Unknown</option>
                <option value="resident">Resident (Schema pending)</option>
                <option value="non_resident">Non-resident (Schema pending)</option>
              </select>
            </label>
          </>
        }
        sort={{ key: urlState.state.sort, direction: urlState.state.dir }}
        onSortChange={(next) => urlState.setSort(next)}
        onPageChange={(page) => urlState.setPage(page)}
        loading={loading}
        error={error}
        onRetry={retry}
        forbidden={forbidden}
        emptyMessage={emptyMessage}
        serverPreferences={serverPrefs}
        preferencesError={prefsError}
        onRetryPreferences={() => void retryPrefRef.current?.()}
        onColumnsSave={handleColumnsSave}
        onColumnsReset={handleColumnsReset}
        onDensityChange={handleDensityChange}
        renderPhoneCard={(p) => {
          const bal = formatBalanceCell(p);
          const contact = formatContactSummary(p);
          return (
            <article className="rounded-xl border border-tideline-line bg-tideline-paper p-3.5 space-y-2.5">
              <div className="flex items-start justify-between gap-2">
                <Link
                  to={urlState.getDetailHref(`/console/users/${p.id}`)}
                  className="inline-flex min-h-11 min-w-0 flex-1 items-center gap-2.5 text-left font-semibold text-tideline-abyss hover:text-tideline-magenta focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta"
                >
                  <PersonAvatar
                    name={personLabel(p)}
                    photoUrl={personPhotoUrl("admin", p.id, p.photoUpdatedAt)}
                    brand={brand}
                    size="md"
                  />
                  <span className="min-w-0 wrap-break-word">{personLabel(p)}</span>
                </Link>
              </div>

              <div className="flex flex-wrap gap-1.5">
                <AccountStatusBadges person={p} />
              </div>

              <dl className="space-y-1 text-xs">
                <div className="flex items-baseline justify-between gap-3">
                  <dt className="shrink-0 text-tideline-muted">Contact</dt>
                  <dd className="tideline-mono min-w-0 truncate text-right text-tideline-abyss">
                    {contact || "—"}
                  </dd>
                </div>
                <div className="flex items-baseline justify-between gap-3">
                  <dt className="shrink-0 text-tideline-muted">Residency</dt>
                  <dd className="min-w-0 truncate text-right text-tideline-muted">— · Schema pending</dd>
                </div>
                <div className="flex items-baseline justify-between gap-3">
                  <dt className="shrink-0 text-tideline-muted">Holds</dt>
                  <dd className="min-w-0 truncate text-right text-tideline-abyss">
                    {p.holds.length > 0 ? (
                      <span className="inline-flex flex-wrap justify-end gap-1">
                        {p.holds.map((h) => (
                          <Link
                            key={`${h.kind}-${h.id}`}
                            to={urlState.getDetailHref(h.href)}
                            className="tideline-mono underline hover:text-tideline-magenta"
                          >
                            {h.label}
                          </Link>
                        ))}
                      </span>
                    ) : (
                      "—"
                    )}
                  </dd>
                </div>
                <div className="flex items-baseline justify-between gap-3">
                  <dt className="shrink-0 text-tideline-muted">Vessels</dt>
                  <dd className="tideline-tabular text-right text-tideline-abyss">
                    {p.vesselCount} vessel{p.vesselCount === 1 ? "" : "s"}
                  </dd>
                </div>
                <div className="flex items-baseline justify-between gap-3">
                  <dt className="shrink-0 text-tideline-muted">Balance</dt>
                  <dd
                    className={`tideline-tabular text-right ${
                      bal.tone === "due"
                        ? "font-semibold text-tideline-magenta"
                        : bal.tone === "zero"
                          ? "text-tideline-abyss"
                          : "text-tideline-muted"
                    }`}
                  >
                    {bal.text}
                  </dd>
                </div>
                <div className="flex items-baseline justify-between gap-3">
                  <dt className="shrink-0 text-tideline-muted">Sign-in</dt>
                  <dd className="min-w-0 truncate text-right text-tideline-slate">
                    {factorKindsText(p.twoFactorKinds)}
                  </dd>
                </div>
                <div className="flex items-baseline justify-between gap-3">
                  <dt className="shrink-0 text-tideline-muted">Preferred contact</dt>
                  <dd className="min-w-0 truncate text-right text-tideline-muted">— · Schema pending</dd>
                </div>
              </dl>

              <div className="flex flex-wrap items-center justify-between gap-2 border-t border-tideline-line pt-2">
                {roles.length > 0 && (
                  <select
                    aria-label={`Role for ${p.email || personLabel(p)}`}
                    value={p.role}
                    disabled={p.id === me?.id || busyPersonId === p.id}
                    title={p.id === me?.id ? "You cannot change your own role." : undefined}
                    onChange={(e) => void changeRole(p, e.target.value)}
                    className="min-h-11 rounded-md border border-tideline-line bg-tideline-paper px-2.5 py-1.5 text-xs font-medium text-tideline-abyss disabled:text-tideline-muted"
                  >
                    {roles.map((r) => (
                      <option key={r.key} value={r.key}>
                        {r.label}
                      </option>
                    ))}
                  </select>
                )}
                {p.status === "active" ? (
                  <button
                    type="button"
                    disabled={busyPersonId === p.id}
                    onClick={() => setBlocking({ id: p.id, name: personLabel(p) })}
                    className="inline-flex min-h-11 items-center rounded-lg px-2 text-xs font-medium text-tideline-magenta hover:underline disabled:opacity-50"
                  >
                    Block in my towns
                  </button>
                ) : (
                  <button
                    type="button"
                    disabled={busyPersonId === p.id}
                    onClick={() => void reactivate(p.id)}
                    className="inline-flex min-h-11 items-center rounded-lg px-2 text-xs font-medium text-tideline-abyss underline hover:text-tideline-magenta disabled:opacity-50"
                  >
                    Unblock
                  </button>
                )}
              </div>
            </article>
          );
        }}
      />

      {blocking && (
        <BlockPersonDialog
          name={blocking.name}
          onClose={() => setBlocking(null)}
          onConfirm={() => {
            const id = blocking.id;
            setBlocking(null);
            void deactivate(id);
          }}
        />
      )}
    </>
  );
}

export default function AdminUsers() {
  const tenant = useTenant();
  if (!tenant) {
    return <PlatformAdminUsers />;
  }
  return <TenantPeopleDirectory />;
}
