import { useCallback, useEffect, useMemo, useRef, useState, type FormEvent, type ReactNode } from "react";
import { useNavigate, useSearchParams } from "react-router";
import type { components } from "@harbor/core";
import { usePageTitle } from "../usePageTitle";
import { api } from "../auth/csrf";
import { factorKindsText } from "../auth/factorKinds";
import { useAuth } from "../auth/AuthProvider";
import { landingFor } from "../auth/landing";
import { goNext } from "../auth/safeNext";
import { tenantSlugFromPath } from "../tenant/base";
import { currentSlug } from "../tenant/context";
import { useFlash } from "../flash/FlashProvider";
import { apiCall, serverField, serverMessage } from "../lib/apiCall";
import { formatDay } from "../lib/format";
import { FieldError, useFormErrors } from "../lib/formErrors";
import { formatPhone } from "../lib/phone";
import { useIsPhone } from "../lib/useIsPhone";
import { StateGlyph, type TidelineState } from "../tideline/StateGlyph";
import { Button } from "../ui/Button";
import { PageShell } from "../ui/PageShell";
import { SortableTable, type SortableTableColumn, type SortableTableView } from "../ui/SortableTable";
import {
  buildDefaultColumnPreferences,
  readColumnPreferences,
  readDensityPreference,
  resetServerTablePreference,
  saveServerTablePreference,
  readServerTablePreferences,
  type ColumnPreferenceDescriptor,
  type TableColumnPreferences,
  type TableDensity,
  type TablePreferencePayload,
} from "../ui/tablePreferences";
import { TextField } from "../ui/TextField";
import {
  selectClass,
  tidelineCalloutActionClass,
  tidelineCardClass,
  tidelinePrimaryButtonClass,
  tidelineSecondaryButtonClass,
  tidelineSurfaceClass,
} from "./shared";

type Person = components["schemas"]["PlatformPerson"];
type PeoplePage = components["schemas"]["PlatformPeoplePage"];
type Filter = "" | "super_users" | "blocked" | "locked" | "no_password" | "unverified";
type ViewKey = "all" | Exclude<Filter, "">;
type Kind = "revoke" | "deactivate" | "email" | "password" | "twofactor" | "unlock" | "signout" | "impersonate";
// The kinds with a form of their own, not one question.
type FormKind = "password" | "twofactor";
type Pending = { id: string; kind: Kind };

const roleLabel = { responsible: "responsible person", backup: "backup" } as const;
const PLATFORM_ACCOUNTS_LIST_KEY = "platform-user-accounts";
const PLATFORM_ACCOUNT_COLUMN_DESCRIPTORS: readonly ColumnPreferenceDescriptor[] = [
  { key: "name", locked: true, defaultVisible: true },
  { key: "email", locked: false, defaultVisible: true },
  { key: "phone", locked: false, defaultVisible: true },
  { key: "authorities", locked: false, defaultVisible: true },
  { key: "role", locked: false, defaultVisible: true },
  { key: "programRole", locked: false, defaultVisible: true },
  { key: "status", locked: false, defaultVisible: true },
  { key: "createdAt", locked: false, defaultVisible: true },
];

const VIEWS: readonly (SortableTableView<ViewKey> & { filter: Filter })[] = [
  { key: "all", filter: "", label: "All" },
  { key: "super_users", filter: "super_users", label: "Superusers" },
  { key: "blocked", filter: "blocked", label: "Blocked" },
  { key: "locked", filter: "locked", label: "Locked" },
  { key: "no_password", filter: "no_password", label: "No password" },
  { key: "unverified", filter: "unverified", label: "Email not verified" },
];

function isFilter(v: string | null): v is Filter {
  return VIEWS.some((view) => view.filter === v);
}

function formatCreatedDate(iso?: string | null): string {
  if (!iso || !/^\d{4}-\d{2}-\d{2}/.test(iso)) return "—";
  return formatDay(iso.slice(0, 10)) || "—";
}

const badgeBase =
  "inline-flex items-center rounded-full border px-2 py-0.5 text-xs font-medium whitespace-nowrap";

type AccountStatusKey = "blocked" | "locked" | "no_password" | "unverified" | "active";

const STATUS_PILL: Record<
  AccountStatusKey,
  { label: string; state: TidelineState; pillClass: string; glyphClass?: string }
> = {
  blocked: {
    label: "Blocked",
    state: "lapses_soon",
    pillClass: `${badgeBase} border-tideline-magenta bg-tideline-paper font-semibold text-tideline-magenta`,
  },
  locked: {
    label: "Locked",
    state: "asked_for",
    pillClass: `${badgeBase} border-tideline-magenta/55 bg-tideline-paper text-tideline-magenta`,
  },
  no_password: {
    label: "No password",
    state: "open",
    pillClass: `${badgeBase} border-tideline-line bg-tideline-paper text-tideline-abyss`,
    glyphClass: "text-tideline-abyss!",
  },
  unverified: {
    label: "Email not verified",
    state: "in_grace",
    pillClass: `${badgeBase} border-tideline-line bg-tideline-shoal/50 text-tideline-abyss`,
    glyphClass: "text-tideline-abyss!",
  },
  active: {
    label: "Active",
    state: "held",
    pillClass: `${badgeBase} border-tideline-line bg-tideline-fog text-tideline-abyss`,
    glyphClass: "text-tideline-abyss!",
  },
};

function accountStatuses(p: Person): AccountStatusKey[] {
  const keys: AccountStatusKey[] = [];
  if (p.status !== "active") keys.push("blocked");
  if (p.locked) keys.push("locked");
  if (!p.hasPassword) keys.push("no_password");
  if (p.email && !p.emailVerified) keys.push("unverified");
  if (keys.length === 0) keys.push("active");
  return keys;
}

function AccountStatusBadges({ person }: { person: Person }) {
  const keys = accountStatuses(person);
  return (
    <span className="inline-flex items-center gap-1.5 whitespace-nowrap">
      {keys.map((key) => {
        const spec = STATUS_PILL[key];
        return (
          <span key={key} className={spec.pillClass}>
            <StateGlyph state={spec.state} label={spec.label} size="sm" className={spec.glyphClass} />
          </span>
        );
      })}
    </span>
  );
}

function SuperuserBadge() {
  return (
    <span className="inline-flex items-center rounded-full border border-tideline-line bg-tideline-shoal/50 px-2 py-0.5 text-xs font-medium whitespace-nowrap text-tideline-abyss">
      Superuser
    </span>
  );
}

function ProgramRoleBadge({ role }: { role: NonNullable<Person["programRole"]> }) {
  return (
    <span className="inline-flex items-center rounded-full border border-tideline-line bg-tideline-fog px-2 py-0.5 text-xs font-medium whitespace-nowrap text-tideline-abyss">
      Program {roleLabel[role]}
    </span>
  );
}

// User Accounts (#266, #315, #418): every account on PierKeeper in a full-width Tideline table.
// Clicking a row opens inline management controls to grant or remove the Superuser role, block
// an account, or help a person who cannot sign in. Search, saved view filter, and page stay in
// the URL. Replacement-person errors show inline on the replacementId field.
export default function PlatformPeople() {
  usePageTitle("User Accounts");
  const flash = useFlash();
  const nav = useNavigate();
  const isPhone = useIsPhone();
  const { me, impersonate, fetchMemberships } = useAuth();
  const [params, setParams] = useSearchParams();
  const q = params.get("q") ?? "";
  const filterParam = params.get("filter");
  const filter: Filter = isFilter(filterParam) ? filterParam : "";
  const page = Math.max(1, Number(params.get("page")) || 1);
  const [query, setQuery] = useState(q);
  const [result, setResult] = useState<PeoplePage | null>(null);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [busy, setBusy] = useState<string | null>(null);
  const [openId, setOpenId] = useState<string | null>(null);
  const [pending, setPending] = useState<Pending | null>(null);
  const [supers, setSupers] = useState<Person[]>([]);
  const [replacementId, setReplacementId] = useState("");
  const [replacementError, setReplacementError] = useState<string | undefined>();
  const loadSeq = useRef(0);
  const prefSeq = useRef(0);
  const panelRef = useRef<HTMLElement>(null);
  const [serverPrefs, setServerPrefs] = useState<TablePreferencePayload | null>(null);
  const [prefsError, setPrefsError] = useState<string | null>(null);
  const latestPrefsRef = useRef<TablePreferencePayload | null>(null);
  const retryPrefRef = useRef<(() => Promise<void>) | null>(null);
  const currentColumnsRef = useRef<TableColumnPreferences>(
    readColumnPreferences(PLATFORM_ACCOUNTS_LIST_KEY, PLATFORM_ACCOUNT_COLUMN_DESCRIPTORS),
  );
  const currentDensityRef = useRef<TableDensity>(
    readDensityPreference(PLATFORM_ACCOUNTS_LIST_KEY, "comfortable"),
  );
  const currentActiveViewRef = useRef<ViewKey>(filter || "all");
  const initialFilterPresentRef = useRef(params.has("filter"));
  const userTouchedViewRef = useRef(false);
  const userEditedColumnsRef = useRef(false);
  const userEditedDensityRef = useRef(false);
  const paramsRef = useRef(params);
  paramsRef.current = params;
  currentActiveViewRef.current = filter || "all";

  useEffect(() => {
    setQuery(q);
  }, [q]);

  const load = useCallback(async () => {
    const seq = ++loadSeq.current;
    setLoadError(null);
    const trimmedQ = q.trim();
    const apiQuery: { q?: string; filter?: Exclude<Filter, "">; page?: number } = {};
    if (trimmedQ) apiQuery.q = trimmedQ;
    if (filter) apiQuery.filter = filter;
    if (page > 1) apiQuery.page = page;
    try {
      const [found, current] = await Promise.all([
        api.GET("/admin/platform/people", { params: { query: apiQuery } }),
        api.GET("/admin/platform/people", { params: { query: { filter: "super_users" } } }),
      ]);
      if (seq !== loadSeq.current) return;
      if (!found.response.ok || !found.data) {
        setLoadError(serverMessage(found.error) ?? "Could not load user accounts.");
        return;
      }
      setResult(found.data);
      if (current.response.ok && current.data) {
        setSupers(current.data.accounts);
      }
    } catch {
      if (seq !== loadSeq.current) return;
      setLoadError("Could not load user accounts.");
    }
  }, [q, filter, page]);

  useEffect(() => {
    void load();
  }, [load]);

  useEffect(() => {
    if (openId && !isPhone) {
      panelRef.current?.scrollIntoView?.({ block: "nearest" });
    }
  }, [openId, isPhone]);

  function clearReplacement() {
    setReplacementId("");
    setReplacementError(undefined);
  }

  function closePanel() {
    setOpenId(null);
    setPending(null);
    clearReplacement();
  }

  function cancelPending() {
    setPending(null);
    clearReplacement();
  }

  function toggleRow(id: string) {
    setPending(null);
    clearReplacement();
    setOpenId((cur) => (cur === id ? null : id));
  }

  function ask(id: string, kind: Kind) {
    setOpenId(id);
    setPending({ id, kind });
    clearReplacement();
  }

  // A refusal on replacementId shows under the choice of the new person, not as a flash.
  const onReplacementError = (_status: number, body?: unknown) => {
    if (serverField(body) !== "replacementId") return false;
    setReplacementError(serverMessage(body));
    return true;
  };
  const replacement = () => (replacementId ? { replacementId } : {});

  function go(next: { q?: string; filter?: Filter; page?: number }, options?: { replace?: boolean }) {
    const p = new URLSearchParams();
    const nq = next.q ?? q;
    const nf = next.filter ?? filter;
    const np = next.page ?? 1;
    if (nq) p.set("q", nq);
    if (nf) p.set("filter", nf);
    if (np > 1) p.set("page", String(np));
    closePanel();
    setParams(p, options);
  }
  const goRef = useRef(go);
  goRef.current = go;

  const loadPreferences = useCallback(async () => {
    const seq = ++prefSeq.current;
    try {
      const items = await readServerTablePreferences();
      if (seq !== prefSeq.current) return;
      setPrefsError(null);
      if (retryPrefRef.current === loadPreferences) {
        retryPrefRef.current = null;
      }
      const match = items.find((item) => item.listKey === PLATFORM_ACCOUNTS_LIST_KEY && item.schemaVersion === 1);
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
        !initialFilterPresentRef.current &&
        !paramsRef.current.has("filter") &&
        !userTouchedViewRef.current &&
        payload.activeView &&
        payload.activeView !== "all"
      ) {
        const matchedView = VIEWS.find((v) => v.key === payload.activeView);
        if (matchedView && matchedView.filter !== "") {
          currentActiveViewRef.current = matchedView.key;
          goRef.current({ filter: matchedView.filter, page: 1 }, { replace: true });
        }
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
      const saved = await saveServerTablePreference(PLATFORM_ACCOUNTS_LIST_KEY, payload);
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
    const saved = await saveServerTablePreference(PLATFORM_ACCOUNTS_LIST_KEY, payload);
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
    currentColumnsRef.current = buildDefaultColumnPreferences(PLATFORM_ACCOUNT_COLUMN_DESCRIPTORS);
    await resetServerTablePreference(PLATFORM_ACCOUNTS_LIST_KEY);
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

  function handleViewPreferenceChange(view: ViewKey) {
    const seq = ++prefSeq.current;
    userTouchedViewRef.current = true;
    currentActiveViewRef.current = view;
    const matched = VIEWS.find((v) => v.key === view);
    go({ filter: matched?.filter ?? "", page: 1 });
    const payload = buildPreferencePayload({ activeView: view });
    latestPrefsRef.current = payload;
    setServerPrefs(payload);
    void persistToolbarPreference(payload, seq);
  }

  // run sends one action and reloads the list when it succeeds.
  async function run<T>(p: Person, call: () => Promise<{ data?: T; error?: unknown; response: Response }>, success: string) {
    setBusy(p.id);
    const res = await apiCall(call, {
      flash,
      success,
      onSuccess: () => void load(),
      onError: (status, body) => onReplacementError(status, body),
    });
    setBusy(null);
    if (res.response.ok) closePanel();
  }

  // The success message names the new person when the change replaced someone in the program.
  function named(p: Person) {
    const who = supers.find((s) => s.id === replacementId);
    return who && p.programRole ? ` ${who.name} is now the program's ${roleLabel[p.programRole]}.` : "";
  }

  const path = (p: Person) => ({ params: { path: { id: p.id } } });
  const setRole = (p: Person, superUser: boolean) =>
    run(p, () => api.PUT("/admin/platform/people/{id}/super-user", { ...path(p), body: { superUser, ...replacement() } }),
      superUser ? `${p.name} is now a super user. They get an email that says so.` : `${p.name} is no longer a super user.${named(p)}`);
  const setStatus = (p: Person, status: "active" | "deactivated") =>
    run(p, () => api.PUT("/admin/platform/people/{id}/status", { ...path(p), body: { status, ...replacement() } }),
      status === "deactivated" ? `${p.name} is blocked from PierKeeper. They cannot sign in anywhere.${named(p)}` : `${p.name}'s account is active again.`);
  const sendEmail = (p: Person) =>
    run(p, () => api.POST("/admin/platform/people/{id}/password-email", path(p)),
      p.hasPassword ? `PierKeeper sent a password reset email to ${p.email}.` : `PierKeeper sent a set-password email to ${p.email}.`);
  const unlock = (p: Person) =>
    run(p, () => api.POST("/admin/platform/people/{id}/unlock", path(p)), `${p.name} can sign in again.`);
  const signOut = (p: Person, self: boolean) =>
    run(p, () => api.POST("/admin/platform/people/{id}/sign-out", path(p)),
      self ? "Your other sessions ended. This session stays open." : `${p.name} is signed out everywhere.`);

  async function signInAs(p: Person) {
    setBusy(p.id);
    const res = await impersonate(p.id, { deferViewer: true });
    if (!res.ok) {
      setBusy(null);
      flash.error(res.message ?? "Could not sign in as this account.");
      return;
    }
    let to = "/";
    try {
      const ml = await fetchMemberships();
      if (ml) to = landingFor(ml);
    } catch {
      // Fallback to root when memberships cannot be read.
    }
    setBusy(null);
    closePanel();
    // Switching into a town mounts a fresh ContextShell AuthProvider; deferring apply()
    // when leaving root prevents <RequireSuperAdmin> from redirecting to "/" prematurely.
    if (tenantSlugFromPath(to.split(/[?#]/)[0]) !== currentSlug()) {
      goNext(nav, to);
      return;
    }
    res.apply?.();
    goNext(nav, to);
  }

  const isSelf = useCallback(
    (p: Person) => Boolean(me?.email && p.email && me.email.toLowerCase() === p.email.toLowerCase()),
    [me?.email],
  );

  const columns = useMemo<SortableTableColumn<Person>[]>(
    () => [
      {
        key: "name",
        label: "Name",
        locked: true,
        sortable: true,
        minWidth: "11rem",
        sortValue: (p) => p.name,
        render: (p) => (
          <>
            <span>{p.name}</span>
            {isSelf(p) && <span className="ml-1.5 text-xs font-normal text-tideline-muted">(you)</span>}
          </>
        ),
      },
      {
        key: "email",
        label: "Email",
        sortable: true,
        minWidth: "12rem",
        sortValue: (p) => p.email || null,
        render: (p) => (p.email ? <span className="tideline-mono text-tideline-abyss">{p.email}</span> : <span className="text-tideline-muted">—</span>),
      },
      {
        key: "phone",
        label: "Phone",
        sortable: true,
        minWidth: "9rem",
        sortValue: (p) => (p.phone ? formatPhone(p.phone) : null),
        render: (p) =>
          p.phone ? (
            <span className="tideline-mono tideline-tabular text-tideline-slate">{formatPhone(p.phone)}</span>
          ) : (
            <span className="text-tideline-muted">—</span>
          ),
      },
      {
        key: "authorities",
        label: "Authorities",
        sortable: true,
        minWidth: "10rem",
        sortValue: (p) => p.municipalities.map((m) => m.name).join(", ") || null,
        render: (p) =>
          p.municipalities.length > 0 ? (
            <span className="text-tideline-abyss" title={p.municipalities.map((m) => m.name).join(", ")}>
              {p.municipalities.map((m) => m.name).join(", ")}
            </span>
          ) : (
            <span className="text-tideline-muted">—</span>
          ),
      },
      {
        key: "role",
        label: "Role",
        sortable: true,
        sortValue: (p) => (p.superUser ? "Superuser" : null),
        render: (p) => (p.superUser ? <SuperuserBadge /> : <span className="text-tideline-muted">—</span>),
      },
      {
        key: "programRole",
        label: "Program role",
        sortable: true,
        sortValue: (p) => (p.programRole ? `Program ${roleLabel[p.programRole]}` : null),
        render: (p) => (p.programRole ? <ProgramRoleBadge role={p.programRole} /> : <span className="text-tideline-muted">—</span>),
      },
      {
        key: "status",
        label: "Status",
        sortable: true,
        sortValue: (p) => accountStatuses(p).map((key) => STATUS_PILL[key].label).join(", "),
        render: (p) => <AccountStatusBadges person={p} />,
      },
      {
        key: "createdAt",
        label: "Created",
        sortable: true,
        tabular: true,
        sortValue: (p) => (p.createdAt ? new Date(p.createdAt) : null),
        render: (p) => formatCreatedDate(p.createdAt),
      },
    ],
    [isSelf],
  );

  function renderManageBody(p: Person) {
    const self = isSelf(p);
    const confirming = pending?.id === p.id ? pending.kind : null;
    const active = p.status === "active";
    const role = p.programRole;
    // Who can take the role: another active super user who holds no program role.
    const candidates = supers.filter((s) => s.superUser && s.status === "active" && s.id !== p.id && !s.programRole);
    const needsReplacement = (confirming === "revoke" || confirming === "deactivate") && role !== undefined;

    if (confirming === "password") {
      return (
        <SetPasswordForm
          person={p}
          self={self}
          onDone={() => {
            closePanel();
            void load();
          }}
          onCancel={cancelPending}
        />
      );
    }

    if (confirming === "twofactor") {
      return (
        <RemoveTwoFactorForm
          person={p}
          onDone={() => {
            closePanel();
            void load();
          }}
          onCancel={cancelPending}
        />
      );
    }

    if (confirming) {
      return (
        <Confirm
          question={question(confirming, p, self)}
          action={actionLabel(confirming)}
          busy={busy === p.id}
          blocked={needsReplacement && !replacementId}
          onConfirm={() =>
            void ({
              revoke: () => setRole(p, false),
              deactivate: () => setStatus(p, "deactivated"),
              email: () => sendEmail(p),
              unlock: () => unlock(p),
              signout: () => signOut(p, self),
              impersonate: () => signInAs(p),
            })[confirming]()
          }
          onCancel={cancelPending}
        >
          {needsReplacement && role && (
            <div className="mb-3">
              <p className="mb-2">
                {p.name} is the program's {roleLabel[role]}. Choose the new {roleLabel[role]}. PierKeeper names them and makes this change in one step.
              </p>
              {candidates.length > 0 ? (
                <label className="block">
                  <span className="mb-1 block font-medium text-tideline-abyss">New {roleLabel[role]}</span>
                  <select
                    className={selectClass}
                    value={replacementId}
                    onChange={(e) => {
                      setReplacementId(e.target.value);
                      setReplacementError(undefined);
                    }}
                  >
                    <option value="">Choose a super user</option>
                    {candidates.map((c) => <option key={c.id} value={c.id}>{c.name}</option>)}
                  </select>
                </label>
              ) : (
                <p>No other super user can take this role. Use the filter "Superusers" or search above, and make another person a super user first.</p>
              )}
              <FieldError msg={replacementError} />
            </div>
          )}
        </Confirm>
      );
    }

    return (
      <div className="grid gap-4 rounded-lg border border-tideline-line bg-tideline-deep p-3 sm:grid-cols-2 sm:p-4">
        <Choices
          title="Sign-in help"
          choices={[
            active && p.email && {
              label: "Send password email",
              description: p.hasPassword ? "Email a link to choose a new password." : "Email a link to set a first password.",
              onSelect: () => ask(p.id, "email"),
            },
            active && {
              label: self ? "Set my password" : "Set password",
              description: self ? "Type a new password. Your other sessions end." : "Type a new password for the person. Their sessions end.",
              onSelect: () => ask(p.id, "password"),
            },
            p.locked && {
              label: "Unlock",
              description: "End the lock after five failed sign-ins now.",
              onSelect: () => ask(p.id, "unlock"),
            },
            {
              label: "Sign out everywhere",
              description: self ? "End your other sessions. This session stays open." : "End every session of the person.",
              onSelect: () => ask(p.id, "signout"),
            },
            (p.twoFactorKinds?.length ?? 0) > 0 && {
              label: "Remove two-factor",
              description: self
                ? "Another super user must remove your two-factor sign-in."
                : "For a person who lost every factor. Confirm who the person is first. Every factor and recovery code goes, and every session ends.",
              disabled: self,
              danger: true,
              onSelect: () => ask(p.id, "twofactor"),
            },
            {
              label: "Sign in as",
              description: p.superUser
                ? "You cannot sign in as a super user."
                : p.email
                  ? "See PierKeeper as this person for one hour. PierKeeper emails them a notice."
                  : "See PierKeeper as this person for one hour. This account has no email, so no email is sent.",
              disabled: p.superUser,
              onSelect: () => ask(p.id, "impersonate"),
            },
          ]}
          busy={busy === p.id}
        />
        <Choices
          title="Access"
          choices={[
            p.superUser
              ? {
                  label: "Remove super user role",
                  description: self
                    ? "Another super user must remove your role."
                    : `The person keeps the account but loses the platform console.${role ? ` You choose the new program ${roleLabel[role]} in the next step.` : ""}`,
                  disabled: self,
                  onSelect: () => ask(p.id, "revoke"),
                }
              : active && {
                  label: "Make super user",
                  description: "Give the person the platform console. They get an email that says so.",
                  onSelect: () => { void setRole(p, true); },
                },
            active
              ? {
                  label: "Block from PierKeeper",
                  description: self
                    ? "Another super user must block your account."
                    : `The person cannot sign in at any municipality.${role ? ` You choose the new program ${roleLabel[role]} in the next step.` : ""}`,
                  disabled: self,
                  danger: true,
                  onSelect: () => ask(p.id, "deactivate"),
                }
              : {
                  label: "Unblock",
                  description: "The person can sign in again.",
                  onSelect: () => { void setStatus(p, "active"); },
                },
          ]}
          busy={busy === p.id}
        />
      </div>
    );
  }

  const rows = result?.accounts ?? [];
  const pages = result ? Math.max(1, Math.ceil(result.total / result.pageSize)) : 1;
  const activeView: ViewKey = filter || "all";
  const openPerson = openId ? rows.find((p) => p.id === openId) ?? null : null;

  const paginationFooter =
    result && pages > 1 ? (
      <nav aria-label="Pages" className="mt-2 flex items-center justify-between text-sm text-tideline-slate">
        <Button
          variant="secondary"
          size="sm"
          className={`${tidelineSecondaryButtonClass} min-h-11 sm:min-h-0`}
          disabled={page <= 1}
          onClick={() => go({ page: page - 1 })}
        >
          Previous
        </Button>
        <span className="tideline-tabular">Page {page} of {pages}</span>
        <Button
          variant="secondary"
          size="sm"
          className={`${tidelineSecondaryButtonClass} min-h-11 sm:min-h-0`}
          disabled={page >= pages}
          onClick={() => go({ page: page + 1 })}
        >
          Next
        </Button>
      </nav>
    ) : undefined;

  return (
    <PageShell
      title="User Accounts"
      subtitle="Every account on PierKeeper. Give or remove the super user role, block an account, or help a person who cannot sign in."
      maxWidth="max-w-none"
    >
      <div className={tidelineSurfaceClass}>
        <SortableTable
          label="User Accounts"
          storageKey={PLATFORM_ACCOUNTS_LIST_KEY}
          columns={columns}
          rows={rows}
          getRowId={(p) => p.id}
          getRowLabel={(p) => p.name}
          onRowOpen={(p) => toggleRow(p.id)}
          serverPreferences={serverPrefs}
          preferencesError={prefsError}
          onRetryPreferences={() => void retryPrefRef.current?.()}
          onColumnsSave={handleColumnsSave}
          onColumnsReset={handleColumnsReset}
          onDensityChange={handleDensityChange}
          views={VIEWS}
          activeView={activeView}
          onViewChange={handleViewPreferenceChange}
          searchValue={query}
          onSearchChange={(next) => {
            setQuery(next);
            go({ q: next, page: 1 }, { replace: true });
          }}
          searchLabel="Email, name or phone"
          searchPlaceholder="Email, name or phone"
          loading={result === null && !loadError}
          error={loadError}
          onRetry={() => void load()}
          emptyMessage={q.trim() ? "No account matches. The person must create an account first." : "No account matches this filter."}
          footer={paginationFooter}
          renderMobileCard={(p) => {
            const self = isSelf(p);
            const isOpen = openId === p.id;
            return (
              <div
                className={`rounded-xl border bg-tideline-paper p-3.5 ${
                  isOpen ? "border-tideline-magenta" : "border-tideline-line hover:bg-tideline-deep/70"
                }`}
              >
                <div className="flex items-start justify-between gap-2">
                  <button
                    type="button"
                    aria-expanded={isOpen}
                    onClick={() => toggleRow(p.id)}
                    className="min-h-11 min-w-0 flex-1 text-left font-semibold text-tideline-abyss hover:text-tideline-magenta focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta"
                  >
                    <span className="wrap-break-word">{p.name}</span>
                    {self && <span className="ml-1.5 text-xs font-normal text-tideline-muted">(you)</span>}
                  </button>
                  {p.superUser && <SuperuserBadge />}
                </div>
                <dl className="mt-1 space-y-1 text-xs">
                  <div className="flex items-center justify-between gap-3">
                    <dt className="shrink-0 text-tideline-muted">Email</dt>
                    <dd className="tideline-mono min-w-0 truncate text-tideline-abyss">{p.email || "—"}</dd>
                  </div>
                  <div className="flex items-center justify-between gap-3">
                    <dt className="shrink-0 text-tideline-muted">Phone</dt>
                    <dd className="tideline-mono tideline-tabular min-w-0 truncate text-tideline-slate">
                      {p.phone ? formatPhone(p.phone) : "—"}
                    </dd>
                  </div>
                  <div className="flex items-center justify-between gap-3">
                    <dt className="shrink-0 text-tideline-muted">Authorities</dt>
                    <dd className="min-w-0 truncate text-tideline-slate">
                      {p.municipalities.length > 0 ? p.municipalities.map((m) => m.name).join(", ") : "—"}
                    </dd>
                  </div>
                  <div className="flex items-center justify-between gap-3">
                    <dt className="shrink-0 text-tideline-muted">Sign-in</dt>
                    <dd className="min-w-0 truncate text-tideline-slate">{factorKindsText(p.twoFactorKinds)}</dd>
                  </div>
                  {p.programRole && (
                    <div className="flex items-center justify-between gap-3">
                      <dt className="shrink-0 text-tideline-muted">Program role</dt>
                      <dd className="min-w-0 truncate text-tideline-abyss">Program {roleLabel[p.programRole]}</dd>
                    </div>
                  )}
                  <div className="flex items-center justify-between gap-3">
                    <dt className="shrink-0 text-tideline-muted">Created</dt>
                    <dd className="tideline-tabular min-w-0 truncate text-tideline-slate">
                      {formatCreatedDate(p.createdAt)}
                    </dd>
                  </div>
                </dl>
                <div className="mt-2 flex flex-wrap gap-1.5">
                  <AccountStatusBadges person={p} />
                </div>
                {isOpen && (
                  <div
                    data-row-ignore-click="true"
                    role="region"
                    aria-label={`Manage ${p.name}`}
                    className="mt-3 border-t border-tideline-line pt-3"
                  >
                    <div className="mb-2 flex items-center justify-between gap-2">
                      <h2 className="text-sm font-semibold text-tideline-abyss">Manage {p.name}</h2>
                      <Button
                        type="button"
                        variant="secondary"
                        size="sm"
                        className={`${tidelineSecondaryButtonClass} min-h-11`}
                        onClick={closePanel}
                      >
                        Close
                      </Button>
                    </div>
                    {renderManageBody(p)}
                  </div>
                )}
              </div>
            );
          }}
        />

        {!isPhone && openPerson && (
          <section
            ref={panelRef}
            aria-label={`Manage ${openPerson.name}`}
            className={`mt-4 ${tidelineCardClass} p-4 sm:p-5`}
          >
            <div className="mb-3 flex flex-wrap items-start justify-between gap-3">
              <div className="min-w-0">
                <div className="flex flex-wrap items-center gap-2">
                  <h2 className="text-base font-semibold text-tideline-abyss">
                    Manage {openPerson.name}
                    {isSelf(openPerson) && <span className="ml-1.5 text-xs font-normal text-tideline-muted">(you)</span>}
                  </h2>
                  {openPerson.superUser && <SuperuserBadge />}
                  {openPerson.programRole && <ProgramRoleBadge role={openPerson.programRole} />}
                  <AccountStatusBadges person={openPerson} />
                </div>
                <div className="mt-1 flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-tideline-slate">
                  {(openPerson.email || openPerson.phone) && (
                    <span className="tideline-mono tideline-tabular">
                      {openPerson.email || formatPhone(openPerson.phone)}
                    </span>
                  )}
                  {openPerson.municipalities.length > 0 && (
                    <span>{openPerson.municipalities.map((m) => m.name).join(", ")}</span>
                  )}
                  <span>{factorKindsText(openPerson.twoFactorKinds)}</span>
                </div>
              </div>
              <Button
                type="button"
                variant="secondary"
                size="sm"
                className={tidelineSecondaryButtonClass}
                onClick={closePanel}
              >
                Close
              </Button>
            </div>
            {renderManageBody(openPerson)}
          </section>
        )}
      </div>
    </PageShell>
  );
}

function question(kind: Exclude<Kind, FormKind>, p: Person, self: boolean): string {
  switch (kind) {
    case "revoke":
      return `Remove ${p.name}'s super user role? They keep their account but lose the platform console.`;
    case "deactivate":
      return `Block ${p.name} from PierKeeper? They cannot sign in at any municipality until you unblock them.`;
    case "email":
      return p.hasPassword
        ? `Send a password reset email to ${p.email}? The link lets the person choose a new password.`
        : `Send a set-password email to ${p.email}? The person has no password yet. The link lets them choose one.`;
    case "unlock":
      return `Unlock ${p.name}'s account? The lock after five failed sign-ins ends now.`;
    case "signout":
      return self
        ? "Sign out everywhere? Your other sessions end. This session stays open."
        : `Sign ${p.name} out everywhere? Every session of the person ends. They must sign in again.`;
    case "impersonate":
      return p.email
        ? `Sign in as ${p.name}? You will see PierKeeper as ${p.name} for up to one hour, and PierKeeper sends an email notice to ${p.email}.`
        : `Sign in as ${p.name}? You will see PierKeeper as ${p.name} for up to one hour. This account has no email, so no email is sent.`;
  }
}

function actionLabel(kind: Exclude<Kind, FormKind>): string {
  return {
    revoke: "Remove the role",
    deactivate: "Block from PierKeeper",
    email: "Send the email",
    unlock: "Unlock",
    signout: "Sign out everywhere",
    impersonate: "Sign in",
  }[kind];
}

type Choice = { label: string; description: string; onSelect: () => void; disabled?: boolean; danger?: boolean };

// Choices is one group of the actions of a row. Each action is a button with a line beside it
// that says what it does. A false entry is an action that does not apply to the person.
function Choices({ title, choices, busy }: { title: string; choices: (Choice | false | "" | undefined)[]; busy: boolean }) {
  const shown = choices.filter((c): c is Choice => !!c);
  return (
    <section aria-label={title}>
      <h3 className="mb-2 text-xs font-semibold uppercase tracking-wide text-tideline-slate">{title}</h3>
      <ul className="space-y-2">
        {shown.map((c) => {
          const id = `choice-${title}-${c.label}`.replace(/\W+/g, "-");
          return (
            <li key={c.label}>
              <button
                type="button"
                disabled={busy || c.disabled}
                aria-describedby={id}
                onClick={c.onSelect}
                className={`min-h-11 sm:min-h-0 text-left text-sm font-medium underline underline-offset-2 disabled:cursor-not-allowed disabled:opacity-50 disabled:no-underline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta ${
                  c.danger
                    ? "text-tideline-magenta decoration-tideline-magenta/40 hover:text-tideline-magenta-hover"
                    : "text-tideline-abyss decoration-tideline-line hover:text-tideline-magenta"
                }`}
              >
                {c.label}
              </button>
              <p id={id} className="text-xs text-tideline-slate">{c.description}</p>
            </li>
          );
        })}
      </ul>
    </section>
  );
}

// Confirm asks one question. children hold what the user must choose first (the new person in a
// program role); blocked keeps the action off until they choose.
function Confirm({ question, action, busy, blocked = false, onConfirm, onCancel, children }: {
  question: string;
  action: string;
  busy: boolean;
  blocked?: boolean;
  onConfirm: () => void;
  onCancel: () => void;
  children?: ReactNode;
}) {
  return (
    <div role="group" aria-label="Confirm" className={tidelineCalloutActionClass}>
      <p className="mb-2">{question}</p>
      {children}
      <div className="flex flex-wrap gap-2">
        <Button size="sm" className={`${tidelinePrimaryButtonClass} min-h-11 sm:min-h-0`} disabled={busy || blocked} onClick={onConfirm}>
          {action}
        </Button>
        <Button variant="secondary" size="sm" className={`${tidelineSecondaryButtonClass} min-h-11 sm:min-h-0`} onClick={onCancel}>
          Cancel
        </Button>
      </div>
    </div>
  );
}

// SetPasswordForm: the super user types the new password two times. The server refuses the
// change when the entries differ or the password is too short, and names the field.
function SetPasswordForm({ person, self, onDone, onCancel }: { person: Person; self: boolean; onDone: () => void; onCancel: () => void }) {
  const flash = useFlash();
  const { errors, setErrors, clearAll } = useFormErrors();
  const [password, setPassword] = useState("");
  const [confirm, setConfirm] = useState("");
  const [busy, setBusy] = useState(false);

  async function submit(e: FormEvent) {
    e.preventDefault();
    clearAll();
    if (password !== confirm) {
      setErrors({ confirmPassword: "The two passwords are not the same. Type the same password two times." });
      return;
    }
    setBusy(true);
    await apiCall(
      () => api.PUT("/admin/platform/people/{id}/password", { params: { path: { id: person.id } }, body: { password, confirmPassword: confirm } }),
      {
        flash,
        success: self
          ? "Your password changed. Your other sessions ended. PierKeeper sent you an email that says so."
          : `${person.name}'s password changed. Their sessions ended.${person.email ? " PierKeeper sent them an email that says so, without the password." : ""}`,
        onSuccess: onDone,
        onError: (status, body) => {
          const err = body as { message?: string; field?: string } | undefined;
          if (status === 400 && err?.field && err.message) {
            setErrors({ [err.field]: err.message });
            return true;
          }
          return false;
        },
      },
    );
    setBusy(false);
  }

  return (
    <form onSubmit={submit} aria-label="Set password" className={tidelineCalloutActionClass}>
      <p className="mb-3">
        {self
          ? "Type your new password two times. Your other sessions end."
          : `Type the new password for ${person.name} two times. Every session of the person ends. Give the password to the person yourself: PierKeeper never emails it.`}
      </p>
      <div className="grid gap-x-3 sm:grid-cols-2">
        <TextField label="New password" type="password" autoComplete="new-password" minLength={10} required value={password}
          onChange={(e) => setPassword(e.target.value)} error={errors.password} />
        <TextField label="Type it again" type="password" autoComplete="new-password" required value={confirm}
          onChange={(e) => setConfirm(e.target.value)} error={errors.confirmPassword} />
      </div>
      <p className="mb-3 text-xs text-tideline-slate">At least 10 characters.</p>
      <div className="flex flex-wrap gap-2">
        <Button size="sm" className={`${tidelinePrimaryButtonClass} min-h-11 sm:min-h-0`} disabled={busy}>Set the password</Button>
        <Button type="button" variant="secondary" size="sm" className={`${tidelineSecondaryButtonClass} min-h-11 sm:min-h-0`} onClick={onCancel}>
          Cancel
        </Button>
      </div>
    </form>
  );
}

// RemoveTwoFactorForm: the super user writes how they confirmed who the person is. The reason
// goes in the platform audit only. The server refuses a short reason and names the field.
function RemoveTwoFactorForm({ person, onDone, onCancel }: { person: Person; onDone: () => void; onCancel: () => void }) {
  const flash = useFlash();
  const { errors, setErrors, clearAll } = useFormErrors();
  const [reason, setReason] = useState("");
  const [busy, setBusy] = useState(false);

  async function submit(e: FormEvent) {
    e.preventDefault();
    clearAll();
    setBusy(true);
    await apiCall(
      () => api.POST("/admin/platform/people/{id}/two-factor/remove", { params: { path: { id: person.id } }, body: { reason } }),
      {
        flash,
        success: `${person.name}'s two-factor sign-in is removed and every session ended.${person.email ? " PierKeeper sent them an email that says so." : ""}`,
        onSuccess: onDone,
        onError: (status, body) => {
          const field = serverField(body);
          if (status === 400 && field) {
            setErrors({ [field]: serverMessage(body) ?? "Check this field." });
            return true;
          }
          return false;
        },
      },
    );
    setBusy(false);
  }

  return (
    <form onSubmit={submit} aria-label="Remove two-factor" className={tidelineCalloutActionClass}>
      <p className="mb-3">
        Remove every second factor and recovery code of {person.name}? Do this only for a person who lost every factor, after you confirm who
        they are outside PierKeeper. Every session of the person ends. They sign in with the password and add a factor again.
      </p>
      <TextField label="How you confirmed who this person is" required minLength={5} maxLength={500} value={reason}
        onChange={(e) => setReason(e.target.value)} error={errors.reason} />
      <p className="mb-3 text-xs text-tideline-slate">The platform audit keeps this reason. The town's Logbook does not show it.</p>
      <div className="flex flex-wrap gap-2">
        <Button size="sm" className={`${tidelinePrimaryButtonClass} min-h-11 sm:min-h-0`} disabled={busy}>Remove two-factor</Button>
        <Button type="button" variant="secondary" size="sm" className={`${tidelineSecondaryButtonClass} min-h-11 sm:min-h-0`} onClick={onCancel}>
          Cancel
        </Button>
      </div>
    </form>
  );
}
