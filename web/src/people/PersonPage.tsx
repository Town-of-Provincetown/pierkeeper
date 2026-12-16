import { useCallback, useEffect, useMemo, useRef, useState, type KeyboardEvent } from "react";
import { Link, useParams } from "react-router";
import type { components } from "@harbor/core";
import { Logbook } from "../activity/Logbook";
import { usePageTitle } from "../usePageTitle";
import { api } from "../auth/csrf";
import { useAuth } from "../auth/AuthProvider";
import { useFlash } from "../flash/FlashProvider";
import { apiCall, serverMessage } from "../lib/apiCall";
import { formatMoment, money } from "../lib/format";
import { buildRecords, type HMRecord } from "../lib/records";
import { myApplicationRecord, myPermitRecord } from "../lib/myRecords";
import { formatWaitingSince, waitlistRank } from "../lib/queueLane";
import { useIsPhone } from "../lib/useIsPhone";
import { ProfileSummary } from "./ProfileSummary";
import { ProfileForm } from "./ProfileForm";
import { PersonAvatar, personPhotoUrl } from "./PersonAvatar";
import { PersonPhotoPicker } from "./PersonPhotoPicker";
import { InsuranceCard } from "./InsuranceSummary";
import type { WaitlistStanding } from "./PersonHeader";
import { Tabs } from "../ui/Tabs";
import { can, PERMISSION_RECORD_SALES, PERMISSION_SEND_MESSAGES } from "../auth/permissions";
import { MemberPermissionsSection } from "./MemberPermissions";
import { PersonContactSection } from "./PersonContactSection";
import { PersonComposer } from "./PersonComposer";
import AddEmailForm from "./AddEmailForm";
import { personLabel } from "./display";
import { formatPhone } from "../lib/phone";
import { BlockPersonDialog } from "./BlockPersonDialog";
import {
  recordInYear,
  recordTabs,
  type RecordTab,
} from "../lib/personFilters";
import { BillingBox } from "../tideline/BillingBox";
import { DetailsCard, DetailsLayout } from "../tideline/DetailsLayout";
import { DocumentsBox } from "../tideline/DocumentsBox";
import { PermitsBox } from "../tideline/PermitsBox";
import {
  FactsBox,
  type FactsBoxContact,
  type FactsBoxFact,
  type FactsBoxStatusItem,
} from "../tideline/FactsBox";
import {
  StateBannerGroup,
  resolveMunicipalityLabel,
  useDetailsCapabilities,
  type StateBannerItem,
} from "../tideline/StateBanner";
import { StateGlyph, type TidelineState } from "../tideline/StateGlyph";
import { VesselsBox } from "../tideline/VesselsBox";
import { TIDELINE_COLORS } from "../tideline/tokens";

type AdminUser = components["schemas"]["AdminUser"];
type MyProfile = components["schemas"]["MyProfile"];
type Vessel = components["schemas"]["Vessel"];
type Policy = components["schemas"]["InsurancePolicy"];
type Invoice = components["schemas"]["Invoice"];

// Everything the page shows, in one shape for both modes.
type Person = {
  userId?: string;
  name: string;
  email: string;
  admin?: AdminUser; // admin mode only: role, account status, verification
  profile: MyProfile;
  vessels: Vessel[];
  policies: Policy[];
  records: { record: HMRecord; needsAction: boolean }[];
  invoices: Invoice[];
  invoicesError: string | null;
};

const DONE_APPS = new Set(["granted", "rejected", "withdrawn"]);

type PhoneTabKey = "overview" | "logbook" | "details";

type UrgentItem = {
  key: string;
  priority: 1 | 2 | 3;
  state: TidelineState;
  reference?: string;
  summary: string;
  detail?: string;
  actionLabel: string;
  to: string;
};

function recordUrgencyRank(item: { record: HMRecord; needsAction: boolean }): number {
  if (item.record.balanceCents > 0) return 0;
  if (item.record.status === "offered") return 1;
  if (item.needsAction) return 2;
  return 3;
}

const PRIMARY_BTN_CLASS =
  "inline-flex min-h-11 items-center justify-center rounded-lg bg-tideline-magenta px-3.5 py-2 text-xs font-semibold text-white transition-colors hover:bg-tideline-magenta-hover focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta sm:min-h-10 motion-reduce:transition-none";

const SECONDARY_BTN_CLASS =
  "inline-flex min-h-11 items-center justify-center rounded-lg border border-tideline-line bg-tideline-paper px-3 py-2 text-xs font-medium text-tideline-abyss transition-colors hover:bg-tideline-fog focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta sm:min-h-10 motion-reduce:transition-none";

const LINK_ACTION_CLASS =
  "inline-flex min-h-11 items-center text-xs font-medium text-tideline-abyss underline decoration-tideline-line underline-offset-3 transition-colors hover:text-tideline-magenta-hover hover:decoration-tideline-magenta-hover focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta rounded-xs sm:min-h-0 motion-reduce:transition-none";

// PersonPage is THE page for one person, in two contexts; the URL decides which (convention #20):
//   personal (/account)            — the signed-in person's own account: their permits and
//                                    applications, invoices, profile, vessels and insurance, with
//                                    links to the pages that edit and pay them.
//   admin    (/console/users/:id)  — the same person as the harbormaster sees them, plus the
//                                    admin-only detail: role, account status and verification,
//                                    deactivate/reactivate, the profile edited in place, the
//                                    invoice actions, and admin links on every record.
// The sections render once here; the mode decides only what is added and where links go.
export default function PersonPage({ mode }: { mode: "personal" | "admin" }) {
  const asAdmin = mode === "admin";
  usePageTitle(asAdmin ? "User" : "My account");
  const { id = "" } = useParams();
  const flash = useFlash();
  const { me } = useAuth();
  const capabilities = useDetailsCapabilities();
  const municipalityLabel = resolveMunicipalityLabel(capabilities);
  const isPhone = useIsPhone();
  const [phoneTab, setPhoneTab] = useState<PhoneTabKey>("overview");
  const phoneTabRefs = useRef<(HTMLButtonElement | null)[]>([]);
  const composerInputRef = useRef<HTMLTextAreaElement | null>(null);
  const pendingComposerFocusRef = useRef(false);
  const [feedRevision, setFeedRevision] = useState(0);
  const [person, setPerson] = useState<Person | null>(null);
  const [notFound, setNotFound] = useState(false);
  const [loadError, setLoadError] = useState(false);
  const [recordsError, setRecordsError] = useState(false);
  const [editingProfile, setEditingProfile] = useState(false);
  // The tabs start where the person most likely needs to look; null = not chosen yet.
  const [recordTab, setRecordTab] = useState<RecordTab | null>(null);
  // Most permits are for a season: typing a year narrows each list to it.
  const [recordYear, setRecordYear] = useState("");
  const [inviting, setInviting] = useState(false);
  const [inviteError, setInviteError] = useState<string | null>(null);
  const [inviteJustSent, setInviteJustSent] = useState(false);
  const activeIdRef = useRef(id);

  useEffect(() => {
    activeIdRef.current = id;
    setInviting(false);
    setInviteError(null);
    setInviteJustSent(false);
  }, [id]);

  const load = useCallback(async () => {
    setLoadError(false);
    if (asAdmin) {
      const { data: user, response } = await api.GET("/admin/users/{id}", { params: { path: { id } } });
      if (response.status !== 200 || !user) {
        setNotFound(true);
        return;
      }
      const path = { params: { path: { id } } };
      const [profile, vessels, policies, apps, permits, invoicesResult] = await Promise.all([
        api.GET("/admin/users/{id}/profile", path),
        api.GET("/admin/users/{id}/vessels", path),
        api.GET("/admin/users/{id}/insurance", path),
        api.GET("/admin/applications", { params: { query: { userId: id } } }),
        api.GET("/admin/permits", { params: { query: { holderUserId: id } } }),
        api
          .GET("/admin/invoices", { params: { query: { holderUserId: id } } })
          .then((res) =>
            res.response.ok && res.data
              ? { ok: true as const, invoices: res.data }
              : { ok: false as const, error: serverMessage(res.error) ?? "Invoices could not be loaded." },
          )
          .catch(() => ({ ok: false as const, error: "Invoices could not be loaded." })),
      ]);
      setRecordsError(!apps.response.ok || !permits.response.ok);
      const records = buildRecords(apps.data ?? [], permits.data ?? []).map((r) => ({
        record: r,
        needsAction: r.lane === "action",
      }));
      if (!user.canInvite) {
        setInviteError(null);
      }
      setPerson({
        userId: user.id,
        name: personLabel(user),
        email: user.email || formatPhone(user.phone),
        admin: user,
        profile: profile.data ?? { fields: [], values: {} },
        vessels: vessels.data ?? [],
        policies: policies.data ?? [],
        records,
        invoices: invoicesResult.ok ? invoicesResult.invoices : [],
        invoicesError: invoicesResult.ok ? null : invoicesResult.error,
      });
      return;
    }
    const [profile, vessels, policies, apps, permits, charges, invoicesResult] = await Promise.all([
      api.GET("/me/profile"),
      api.GET("/vessels/mine"),
      api.GET("/insurance-policies/mine"),
      api.GET("/applications/mine"),
      api.GET("/permits/mine"),
      api.GET("/charges/mine"),
      api
        .GET("/invoices/mine")
        .then((res) =>
          res.response.ok && res.data
            ? { ok: true as const, invoices: res.data.invoices ?? [] }
            : { ok: false as const, error: serverMessage(res.error) ?? "Invoices could not be loaded." },
        )
        .catch(() => ({ ok: false as const, error: "Invoices could not be loaded." })),
    ]);
    setRecordsError(!apps.response.ok || !permits.response.ok || !charges.response.ok);
    const allCharges = charges.data?.charges ?? [];
    const records = [
      ...(apps.data ?? [])
        .filter((a) => a.status !== "granted")
        .map((a) => myApplicationRecord(a, allCharges.filter((c) => c.applicationId === a.id && !c.permitId))),
      ...(permits.data ?? []).map((p) => myPermitRecord(p, allCharges.filter((c) => c.permitId === p.id))),
    ];
    setPerson({
      name: me?.displayName || me?.email || "",
      email: me?.email ?? "",
      profile: profile.data ?? { fields: [], values: {} },
      vessels: vessels.data ?? [],
      policies: policies.data ?? [],
      records,
      invoices: invoicesResult.ok ? invoicesResult.invoices : [],
      invoicesError: invoicesResult.ok ? null : invoicesResult.error,
    });
  }, [asAdmin, id, me?.displayName, me?.email]);

  // A failed request (the network dropped) must not leave the page loading forever with an
  // unhandled error: say so, and let the person reload.
  const reload = useCallback(async () => {
    try {
      await load();
    } catch {
      setLoadError(true);
      flash.error("This page could not load. Check your connection and reload the page.");
    }
  }, [load, flash]);

  useEffect(() => {
    void reload();
  }, [reload]);

  useEffect(() => {
    if (isPhone && phoneTab === "logbook" && pendingComposerFocusRef.current) {
      pendingComposerFocusRef.current = false;
      composerInputRef.current?.focus();
    }
  }, [isPhone, phoneTab]);

  const [confirmBlock, setConfirmBlock] = useState(false);
  const documentsSource = useMemo(
    () =>
      asAdmin
        ? ({ kind: "admin-user", userId: id } as const)
        : ({ kind: "mine" } as const),
    [asAdmin, id],
  );
  async function setStatus(action: "deactivate" | "reactivate") {
    const path = { params: { path: { id } } };
    await apiCall(
      () =>
        action === "deactivate"
          ? api.POST("/admin/users/{id}/deactivate", path)
          : api.POST("/admin/users/{id}/reactivate", path),
      {
        flash,
        success: action === "deactivate" ? "Blocked in your towns." : "Unblocked.",
        onSuccess: () => {
          setInviteError(null);
          void reload();
        },
      },
    );
  }

  async function sendInvitation() {
    const target = person?.admin;
    if (!target || inviting) return;
    const targetId = target.id;
    setInviting(true);
    setInviteError(null);
    try {
      const { data, error, response } = await api.POST("/admin/users/{id}/invite", {
        params: { path: { id: targetId } },
      });
      if (activeIdRef.current !== targetId) return;
      if (response.ok && data) {
        setInviteJustSent(true);
        setInviteError(null);
        setPerson((cur) =>
          cur?.admin && cur.admin.id === targetId
            ? {
                ...cur,
                admin: {
                  ...cur.admin,
                  canInvite: false,
                  inviteBlockedReason: "cooldown",
                  inviteCooldownUntil: data.cooldownUntil,
                },
              }
            : cur,
        );
        flash.success(`Invitation sent to ${target.email}.`);
        setFeedRevision((n) => n + 1);
        return;
      }
      if (response.status === 429) {
        const errBody = error as { message?: string; cooldownUntil?: string } | undefined;
        setInviteJustSent(false);
        setInviteError(null);
        setPerson((cur) =>
          cur?.admin && cur.admin.id === targetId
            ? {
                ...cur,
                admin: {
                  ...cur.admin,
                  canInvite: false,
                  inviteBlockedReason: "cooldown",
                  inviteCooldownUntil: errBody?.cooldownUntil ?? cur.admin.inviteCooldownUntil ?? null,
                },
              }
            : cur,
        );
        return;
      }
      const msg = serverMessage(error) ?? "Could not send the invitation. Try again.";
      setInviteError(msg);
      if (response.status === 400 || response.status === 409) {
        void reload();
      }
    } catch {
      if (activeIdRef.current !== targetId) return;
      setInviteError("Could not send the invitation. Check your connection and try again.");
    } finally {
      if (activeIdRef.current === targetId) setInviting(false);
    }
  }

  const back = asAdmin ? { to: "/console/users", label: "People" } : undefined;
  const overviewLabel = asAdmin ? "Person overview" : "My account";

  if (notFound) {
    return (
      <DetailsLayout
        backLink={asAdmin ? undefined : back}
        breadcrumb={
          asAdmin
            ? { parent: { to: "/console/users", label: "People" }, current: "Person not found" }
            : undefined
        }
        factsBox={
          <FactsBox
            ariaLabel={overviewLabel}
            status="empty"
            title="Person not found"
            emptyMessage="We could not find that person."
          />
        }
      />
    );
  }
  if (loadError && !person) {
    return (
      <DetailsLayout
        backLink={asAdmin ? undefined : back}
        breadcrumb={
          asAdmin
            ? { parent: { to: "/console/users", label: "People" }, current: "Person" }
            : undefined
        }
        factsBox={
          <FactsBox
            ariaLabel={overviewLabel}
            status="error"
            title={asAdmin ? "Person" : "My account"}
            errorMessage={asAdmin ? "Person details could not be loaded." : "Account details could not be loaded."}
            retryLabel="Try again"
            onRetry={reload}
          />
        }
      />
    );
  }
  if (!person) {
    return (
      <DetailsLayout
        backLink={asAdmin ? undefined : back}
        breadcrumb={
          asAdmin
            ? { parent: { to: "/console/users", label: "People" }, current: "Person", loading: true }
            : undefined
        }
        factsBox={
          <FactsBox
            ariaLabel={overviewLabel}
            status="loading"
            title={asAdmin ? "Person" : "My account"}
            loadingMessage="Loading…"
          />
        }
      />
    );
  }

  const p = person;
  const values = (p.profile.values ?? {}) as Record<string, unknown>;
  const openInvoices = p.invoices.filter((i) => i.status === "open" && i.balanceCents > 0);
  const balanceCents = openInvoices.reduce((n, i) => n + i.balanceCents, 0);
  const activePermits = p.records.filter((r) => r.record.statusKind === "permit" && r.record.status === "active").length;
  const inProgress = p.records.filter(
    (r) => r.record.statusKind === "application" && !DONE_APPS.has(r.record.status),
  ).length;
  const waitlists: WaitlistStanding[] = p.records
    .filter(
      ({ record: r }) =>
        r.statusKind === "application" &&
        (r.status === "waitlisted" || r.status === "offered") &&
        r.waitlistPosition != null,
    )
    .map(({ record: r }) => ({
      key: r.key,
      permitTypeName: r.typeName,
      status: r.status,
      position: r.waitlistPosition as number,
      size: r.waitlistSize,
      href: r.href,
    }));
  // Urgent items first: unpaid balances, then offered waitlists, then other pending actions.
  const records = [...p.records].sort((a, b) => recordUrgencyRank(a) - recordUrgencyRank(b));
  const urgentItems: UrgentItem[] = [];
  if (balanceCents > 0) {
    urgentItems.push({
      key: "urgent-balance",
      priority: 1,
      state: "lapses_soon",
      reference: openInvoices.length === 1 ? openInvoices[0].reference : undefined,
      summary: `${money(balanceCents)} due`,
      detail: openInvoices.length === 1 ? `Invoice ${openInvoices[0].reference}` : `${openInvoices.length} open invoices`,
      actionLabel: asAdmin ? "Record payment" : `Pay ${money(balanceCents)}`,
      to: asAdmin
        ? `/console/invoices/${openInvoices[0]?.id ?? ""}`
        : openInvoices.length === 1
          ? `/invoices/${openInvoices[0].id}`
          : "/applications",
    });
  }
  for (const w of waitlists) {
    if (w.status !== "offered") continue;
    const rank = waitlistRank(w.position, w.size);
    urgentItems.push({
      key: `urgent-offered-${w.key}`,
      priority: 2,
      state: "offered",
      summary: `${w.permitTypeName} · Offered`,
      detail: rank ? `Waitlist ${rank}` : undefined,
      actionLabel: asAdmin ? "Open" : "Respond",
      to: w.href,
    });
  }
  for (const { record: r, needsAction } of records) {
    if (!needsAction || r.status === "offered") continue;
    const onlyUnpaidBalance =
      r.statusKind === "permit" &&
      r.status === "active" &&
      r.balanceCents > 0 &&
      !r.conditional &&
      Boolean(r.permitNumber);
    if (onlyUnpaidBalance) continue;
    urgentItems.push({
      key: `urgent-action-${r.key}`,
      priority: 3,
      state: "asked_for",
      reference: r.permitNumber || r.reference,
      summary: `${r.typeName} · ${r.next || r.status}`,
      actionLabel: !asAdmin && r.status === "awaiting_applicant" ? "Reply" : asAdmin ? "Review" : "Open",
      to: r.href,
    });
  }
  urgentItems.sort((x, y) => x.priority - y.priority);
  const inYear = records.filter((r) => recordInYear(r.record, recordYear));
  const inRecordTab = (t: RecordTab) => inYear.filter((r) => recordTabs(r.record).includes(t));
  const pendingCount = inRecordTab("pending").length;
  // Open on Pending when something is outstanding, else on Active.
  const rTab: RecordTab = recordTab ?? (pendingCount > 0 ? "pending" : "active");
  const shownRecords = inRecordTab(rTab);
  const RECORD_EMPTY: Record<RecordTab, string> = {
    pending: "Nothing is outstanding.",
    active: "No active permits.",
    expired: "Nothing expired or closed.",
  };
  const a = p.admin;

  const handleUpdatedAdminUser = (u: AdminUser) => {
    setInviteError(null);
    if (!a?.email && u.email && u.inviteBlockedReason === "cooldown") {
      setInviteJustSent(true);
    }
    setPerson((cur) => (cur ? { ...cur, admin: u, name: personLabel(u), email: u.email || formatPhone(u.phone) } : cur));
  };

  const isMissingEmail = Boolean(a && (!a.email || a.inviteBlockedReason === "missing_email"));
  const isUnclaimedWithEmail = Boolean(
    a &&
      a.email &&
      (a.canInvite ||
        a.inviteBlockedReason === "cooldown" ||
        a.inviteBlockedReason === "member_deactivated" ||
        a.inviteBlockedReason === "identity_deactivated" ||
        a.inviteBlockedReason === "login_locked"),
  );

  const banners: StateBannerItem[] = [];
  if (a && isMissingEmail) {
    let description: StateBannerItem["description"];
    let tone: StateBannerItem["tone"] = "action";
    if (a.status !== "active") {
      tone = "neutral";
      description = `${p.name} has no email address and is blocked in ${municipalityLabel}. Unblock them and add an email address before sending an invitation.`;
    } else if (a.inviteBlockedReason === "identity_deactivated") {
      tone = "neutral";
      description = "Cannot send an invitation because this account is deactivated.";
    } else if (a.contactLockedReason) {
      description = <p>{a.contactLockedReason}</p>;
    } else {
      description = (
        <div className="space-y-3">
          <p>Add an email address so this person can sign in, view permits, and pay online.</p>
          <AddEmailForm userId={a.id} idPrefix="banner-add-email" embedded tideline onAdded={handleUpdatedAdminUser} />
        </div>
      );
    }
    banners.push({
      id: "no-account",
      tone,
      glyphState: "open",
      glyphLabel: "No account",
      role: "note",
      ariaLabel: "No account",
      title: `${p.name} has no account yet.`,
      description,
    });
  } else if (a && isUnclaimedWithEmail) {
    if (a.canInvite) {
      banners.push({
        id: "no-account",
        tone: "action",
        glyphState: "open",
        glyphLabel: "No account",
        role: "note",
        ariaLabel: "No account",
        title: `${p.name} has no account yet.`,
        description: (
          <div className="space-y-2">
            <p>
              Send an invitation to <span className="font-medium text-tideline-abyss">{a.email}</span> so {p.name} can
              set a password, view permits, pay online, and reply to messages.
            </p>
            {inviteError && (
              <div
                role="alert"
                className="flex flex-wrap items-center gap-2 rounded-lg border border-tideline-magenta/40 bg-tideline-paper px-3 py-2 text-xs text-tideline-abyss"
              >
                <span>{inviteError}</span>
                <button
                  type="button"
                  disabled={inviting}
                  onClick={() => void sendInvitation()}
                  className="inline-flex min-h-11 items-center justify-center rounded-md border border-tideline-line bg-tideline-paper px-2.5 py-1 text-xs font-medium text-tideline-abyss transition-colors hover:bg-tideline-fog focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta disabled:opacity-50 sm:min-h-8 motion-reduce:transition-none"
                >
                  Retry
                </button>
              </div>
            )}
          </div>
        ),
        actions: [
          {
            label: inviting ? "Sending…" : "Send an invitation",
            variant: "primary",
            disabled: inviting,
            onClick: () => void sendInvitation(),
          },
        ],
      });
    } else if (a.inviteBlockedReason === "cooldown") {
      banners.push({
        id: "no-account",
        tone: "info",
        glyphState: "open",
        glyphLabel: "No account",
        role: "note",
        ariaLabel: "No account",
        title: inviteJustSent ? "Invitation sent." : `${p.name} has no account yet.`,
        description: (
          <p>
            {inviteJustSent ? "A password setup link was sent to " : "An invitation was already sent to "}
            <span className="font-medium text-tideline-abyss">{a.email}</span>. Wait 15 minutes before sending another
            {a.inviteCooldownUntil ? (
              <>
                {" "}
                (available after <span className="tideline-tabular">{formatMoment(a.inviteCooldownUntil)}</span>)
              </>
            ) : null}
            .
          </p>
        ),
      });
    } else if (a.inviteBlockedReason === "member_deactivated") {
      banners.push({
        id: "no-account",
        tone: "neutral",
        glyphState: "open",
        glyphLabel: "No account",
        role: "note",
        ariaLabel: "No account",
        title: `${p.name} has no account yet.`,
        description: `Cannot send an invitation while ${p.name} is blocked in ${municipalityLabel}. Unblock them first.`,
      });
    } else if (a.inviteBlockedReason === "identity_deactivated") {
      banners.push({
        id: "no-account",
        tone: "neutral",
        glyphState: "open",
        glyphLabel: "No account",
        role: "note",
        ariaLabel: "No account",
        title: `${p.name} has no account yet.`,
        description: "Cannot send an invitation because this account is deactivated.",
      });
    } else if (a.inviteBlockedReason === "login_locked") {
      banners.push({
        id: "no-account",
        tone: "neutral",
        glyphState: "open",
        glyphLabel: "No account",
        role: "note",
        ariaLabel: "No account",
        title: `${p.name} has no account yet.`,
        description: "Cannot send an invitation while this account is temporarily locked. Try again after the lock expires.",
      });
    }
  }
  if (a && a.status !== "active") {
    banners.push({
      id: "blocked-account",
      tone: "alert",
      role: "note",
      ariaLabel: "Blocked account",
      title: `Blocked in ${municipalityLabel}.`,
      description: `${p.name} cannot apply, pay online, or send messages while access is suspended.`,
      actions: [
        {
          label: "Unblock",
          variant: "primary",
          onClick: () => void setStatus("reactivate"),
        },
      ],
    });
  }

  const contacts: FactsBoxContact[] = [];
  const contactEmail = a ? a.email : me?.email;
  if (contactEmail) {
    contacts.push({
      key: "email",
      text: contactEmail,
      kind: "email",
      href: `mailto:${contactEmail}`,
    });
  }
  if (a?.phone) {
    contacts.push({
      key: "phone",
      text: formatPhone(a.phone),
      kind: "phone",
      href: `tel:${a.phone}`,
    });
  }

  const facts: FactsBoxFact[] = [
    { key: "active-permits", label: "Active permits", value: String(activePermits), tabular: true },
    { key: "in-progress", label: "In progress", value: String(inProgress), tabular: true },
    {
      key: "balance-due",
      label: "Balance due",
      value: p.invoicesError ? (
        <span className="text-tideline-slate">Unavailable</span>
      ) : (
        <span className={balanceCents > 0 ? "font-semibold text-tideline-magenta" : undefined}>
          {money(balanceCents)}
        </span>
      ),
      tabular: !p.invoicesError,
    },
  ];

  const statusGlyphs: FactsBoxStatusItem[] = [];
  if (a) {
    statusGlyphs.push({
      key: "account-status",
      state: a.status === "active" ? "held" : "asked_for",
      label: a.status === "active" ? "Active account" : "Blocked",
    });
    if (a.email) {
      statusGlyphs.push({
        key: "email-status",
        state: a.emailVerified ? "held" : "asked_for",
        label: a.emailVerified ? "Email verified" : "Email not verified",
      });
      if (isUnclaimedWithEmail) {
        statusGlyphs.push({
          key: "invite-status",
          state: "open",
          label: "No account",
        });
      }
    } else {
      statusGlyphs.push({
        key: "email-status",
        state: "open",
        label: "No sign-in yet",
      });
    }
  }
  statusGlyphs.push(
    p.invoicesError
      ? {
          key: "balance-status",
          state: "asked_for",
          label: "Billing unavailable",
        }
      : {
          key: "balance-status",
          state: balanceCents > 0 ? "lapses_soon" : "held",
          label: balanceCents > 0 ? `${money(balanceCents)} due` : "$0.00 due",
        },
  );

  const headerActions = a ? (
    isPhone ? (
      <div className="grid w-full grid-cols-2 gap-2 pt-1">
        {a.phone && (
          <a href={`tel:${a.phone}`} className={SECONDARY_BTN_CLASS}>
            Call {formatPhone(a.phone)}
          </a>
        )}
        {a.status === "active" && a.email && can(me, PERMISSION_SEND_MESSAGES) && capabilities.messagingEnabled && (
          <button
            type="button"
            onClick={() => {
              pendingComposerFocusRef.current = true;
              setPhoneTab("logbook");
            }}
            className={PRIMARY_BTN_CLASS}
          >
            Message
          </button>
        )}
        {a.status === "active" && (
          <Link to={`/console/issue?customer=${a.id}`} className={PRIMARY_BTN_CLASS}>
            Issue a permit
          </Link>
        )}
        {a.status === "active" && can(me, PERMISSION_RECORD_SALES) && (
          <Link to={`/console/sell?customer=${a.id}`} className={SECONDARY_BTN_CLASS}>
            Sell
          </Link>
        )}
        {a.status === "active" && (
          <button type="button" onClick={() => setConfirmBlock(true)} className={SECONDARY_BTN_CLASS}>
            Block in my towns
          </button>
        )}
      </div>
    ) : a.status === "active" ? (
      <>
        <Link to={`/console/issue?customer=${a.id}`} className={PRIMARY_BTN_CLASS}>
          Issue a permit
        </Link>
        {can(me, PERMISSION_RECORD_SALES) && (
          <Link to={`/console/sell?customer=${a.id}`} className={SECONDARY_BTN_CLASS}>
            Sell
          </Link>
        )}
        <button type="button" onClick={() => setConfirmBlock(true)} className={SECONDARY_BTN_CLASS}>
          Block in my towns
        </button>
      </>
    ) : undefined
  ) : isPhone ? (
    <div className="grid w-full grid-cols-2 gap-2 pt-1">
      {capabilities.messagingEnabled && (
        <Link to="/account/messages/office" className={PRIMARY_BTN_CLASS}>
          Message
        </Link>
      )}
      <Link to="/account/profile" className={SECONDARY_BTN_CLASS}>
        Edit my profile
      </Link>
    </div>
  ) : (
    <Link to="/account/profile" className={SECONDARY_BTN_CLASS}>
      Edit my profile
    </Link>
  );

  const viewerRoleLabel = asAdmin ? (capabilities.isSupportView ? "Superuser" : "Admin") : "Customer";
  const viewerPermissions = asAdmin
    ? capabilities.isSupportView
      ? [
          "read, logged",
          ...(a?.status === "active" && !a?.contactLockedReason ? ["edit person details"] : []),
          ...(capabilities.canSendMessages ? [`message as ${municipalityLabel}`] : []),
          ...(capabilities.canIssuePermits ? ["issue permits"] : []),
        ]
      : [
          "read all records",
          ...(!a?.contactLockedReason ? ["edit person details"] : []),
          ...(can(me, PERMISSION_RECORD_SALES) || capabilities.canIssuePermits ? ["record payments"] : []),
          ...(capabilities.canSendMessages ? [`message as ${municipalityLabel}`] : []),
          "block in granted towns",
        ]
    : [
        "read own records",
        "pay invoices",
        ...(capabilities.messagingEnabled ? [`reply to ${municipalityLabel}`] : []),
        ...(capabilities.permitsEnabled ? ["apply for permits"] : []),
      ];

  const firstReplyHref =
    urgentItems.find((item) => item.priority > 1)?.to ??
    (capabilities.messagingEnabled ? "/account/messages/office" : "/applications");

  const phoneStickyHeader = isPhone ? (
    <header
      aria-label="Person summary bar"
      className="sticky top-0 z-20 -mx-4 -mt-4 mb-4 flex min-h-12 items-center justify-between gap-2 border-b border-tideline-line bg-tideline-paper/95 px-3 py-1 backdrop-blur-sm"
    >
      <Link
        to={asAdmin ? "/console/users" : "/"}
        className="inline-flex min-h-11 shrink-0 items-center rounded-lg px-2 text-xs font-medium text-tideline-abyss transition-colors hover:bg-tideline-fog focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta motion-reduce:transition-none"
      >
        {asAdmin ? "← People" : "← Chart"}
      </Link>
      <span className="min-w-0 flex-1 truncate text-center text-sm font-semibold text-tideline-abyss">
        {p.name || (asAdmin ? "Person" : "My account")}
      </span>
      {balanceCents > 0 ? (
        <span className="shrink-0 tideline-tabular text-xs font-semibold text-tideline-magenta">
          {money(balanceCents)}
        </span>
      ) : (
        <Link
          to="/"
          className="inline-flex min-h-11 shrink-0 items-center rounded-lg px-2.5 text-xs font-medium text-tideline-slate transition-colors hover:bg-tideline-fog hover:text-tideline-abyss focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta motion-reduce:transition-none"
        >
          Chart
        </Link>
      )}
    </header>
  ) : undefined;

  const needsAttentionCard =
    urgentItems.length > 0 && (isPhone || !asAdmin) ? (
      <section
        aria-label="Needs attention"
        className="space-y-2.5 rounded-2xl border border-tideline-magenta/30 border-l-[3px] border-l-tideline-magenta bg-tideline-paper p-3.5 sm:p-4"
      >
        <div className="flex flex-wrap items-center justify-between gap-2">
          <StateGlyph
            state="asked_for"
            label={
              !isPhone && !asAdmin
                ? `${urgentItems.length} ${urgentItems.length === 1 ? "item needs" : "items need"} you`
                : "Needs attention"
            }
            size="sm"
          />
          {!isPhone && !asAdmin && (
            <div className="flex flex-wrap items-center gap-2">
              {balanceCents > 0 && (
                <Link
                  to={openInvoices.length === 1 ? `/invoices/${openInvoices[0].id}` : "/applications"}
                  className={PRIMARY_BTN_CLASS}
                >
                  Pay {money(balanceCents)}
                </Link>
              )}
              {(urgentItems.some((item) => item.priority > 1) || capabilities.messagingEnabled) && (
                <Link
                  to={firstReplyHref}
                  className={balanceCents === 0 ? PRIMARY_BTN_CLASS : SECONDARY_BTN_CLASS}
                >
                  Reply
                </Link>
              )}
            </div>
          )}
        </div>
        <ul className="divide-y divide-tideline-line/70">
          {urgentItems.map((item, idx) => (
            <li key={item.key} className="flex flex-wrap items-center justify-between gap-2 py-2 first:pt-0 last:pb-0">
              <div className="min-w-0 flex-1 space-y-0.5">
                <div className="flex flex-wrap items-center gap-1.5 text-xs font-medium text-tideline-abyss">
                  <StateGlyph state={item.state} label={item.summary} size="sm" className="min-w-0" />
                </div>
                {(item.reference || item.detail) && (
                  <div className="flex flex-wrap items-center gap-1.5 text-xs text-tideline-muted">
                    {item.reference && <span className="tideline-mono font-medium text-tideline-abyss">{item.reference}</span>}
                    {item.reference && item.detail && <span aria-hidden="true">·</span>}
                    {item.detail && <span className="tideline-tabular">{item.detail}</span>}
                  </div>
                )}
              </div>
              {isPhone && (
                <Link
                  to={item.to}
                  className={idx === 0 || item.priority === 1 ? PRIMARY_BTN_CLASS : SECONDARY_BTN_CLASS}
                >
                  {item.actionLabel}
                </Link>
              )}
            </li>
          ))}
        </ul>
      </section>
    ) : null;

  const phoneTabs: { key: PhoneTabKey; label: string }[] = [
    { key: "overview", label: "Overview" },
    { key: "logbook", label: asAdmin ? "Logbook" : "Messages" },
    { key: "details", label: "Details" },
  ];

  function handlePhoneTabKeyDown(e: KeyboardEvent<HTMLDivElement>) {
    const idx = phoneTabs.findIndex((t) => t.key === phoneTab);
    let next = -1;
    if (e.key === "ArrowRight") next = (idx + 1) % phoneTabs.length;
    else if (e.key === "ArrowLeft") next = (idx - 1 + phoneTabs.length) % phoneTabs.length;
    else if (e.key === "Home") next = 0;
    else if (e.key === "End") next = phoneTabs.length - 1;
    if (next < 0) return;
    e.preventDefault();
    setPhoneTab(phoneTabs[next].key);
    phoneTabRefs.current[next]?.focus();
  }

  const profileSection = (
    <DetailsCard
      title="Profile"
      action={
        asAdmin ? (
          !editingProfile &&
          p.profile.fields.length > 0 && (
            <button type="button" onClick={() => setEditingProfile(true)} className={LINK_ACTION_CLASS}>
              Edit profile
            </button>
          )
        ) : (
          <Link to="/account/profile" className={LINK_ACTION_CLASS}>
            Edit
          </Link>
        )
      }
    >
      {asAdmin && editingProfile && p.userId ? (
        <ProfileForm
          fields={p.profile.fields}
          initial={values}
          userId={p.userId}
          idPrefix="user-profile"
          onDone={() => setEditingProfile(false)}
          onSaved={reload}
        />
      ) : (
        <ProfileSummary fields={p.profile.fields} values={values} />
      )}
    </DetailsCard>
  );

  const vesselsSection = (
    <VesselsBox
      vessels={p.vessels}
      policies={p.policies}
      mode={asAdmin ? "admin" : "personal"}
      onHeroChanged={asAdmin ? undefined : reload}
      action={
        !asAdmin ? (
          <Link to="/account/vessels" className={LINK_ACTION_CLASS}>
            Manage
          </Link>
        ) : undefined
      }
    />
  );

  const insuranceSection = (
    <DetailsCard
      title="Insurance policies"
      status={p.policies.length === 0 ? "empty" : "ready"}
      emptyMessage="No insurance policies."
      action={
        !asAdmin && (
          <Link to="/account/insurance" className={LINK_ACTION_CLASS}>
            Manage
          </Link>
        )
      }
    >
      <div className="space-y-3">
        {p.policies.map((pol) => (
          <InsuranceCard key={pol.id} ins={pol} mode={mode} />
        ))}
      </div>
    </DetailsCard>
  );

  const documentsSection = (
    <DocumentsBox source={documentsSource} mode={mode} />
  );

  const permitsSection = (
    <PermitsBox
      items={shownRecords.map(({ record, needsAction }) => ({
        record,
        needsAction: needsAction || record.paymentState === "open" || record.balanceCents > 0,
      }))}
      totalCount={records.length}
      mode={mode}
      error={recordsError}
      onRetry={reload}
      onRefresh={reload}
      issueHref={a && a.status === "active" ? `/console/issue?customer=${encodeURIComponent(a.id)}` : null}
      missingOwnerMessage={
        a && a.status !== "active"
          ? `${p.name} is blocked in ${municipalityLabel} and cannot receive a new permit.`
          : null
      }
      headerAction={
        !asAdmin ? (
          <Link to="/applications" className={PRIMARY_BTN_CLASS}>
            Pay or reply in My permits →
          </Link>
        ) : undefined
      }
      emptyMessage="No permits or applications."
      emptyContent={
        !asAdmin ? (
          <p className="text-sm text-tideline-slate">
            No permits or applications yet.{" "}
            <Link to="/apply" className={LINK_ACTION_CLASS}>
              Apply for a permit →
            </Link>
          </p>
        ) : undefined
      }
      filteredEmptyMessage={/^\d{4}$/.test(recordYear) ? `Nothing here for ${recordYear}.` : RECORD_EMPTY[rTab]}
      toolbar={
        <div className="flex flex-wrap items-end justify-between gap-3">
          <Tabs
            label="Permits and applications"
            brand={TIDELINE_COLORS.magenta}
            value={rTab}
            onChange={setRecordTab}
            tabs={[
              { key: "pending", label: "Pending", count: pendingCount },
              { key: "active", label: "Active", count: inRecordTab("active").length },
              { key: "expired", label: "Expired", count: inRecordTab("expired").length },
            ]}
          />
          <YearField label="Permit year" value={recordYear} onChange={setRecordYear} />
        </div>
      }
      renderExtra={(item) => <WaitlistRowNote record={item.record} />}
    />
  );

  const billingSection = (
    <BillingBox
      mode={mode}
      userId={a?.id}
      invoices={p.invoices}
      invoicesStatus={p.invoicesError ? "error" : "ready"}
      invoicesError={p.invoicesError}
      onRetryInvoices={() => void reload()}
      onInvoicesChanged={reload}
    />
  );

  const personComposerSection =
    asAdmin && a ? (
      <PersonComposer
        key={`composer-${a.id}`}
        user={a}
        municipalityName={municipalityLabel}
        canSendPermission={can(me, PERMISSION_SEND_MESSAGES)}
        messagingEnabled={capabilities.messagingEnabled}
        textareaRef={composerInputRef}
        onSent={() => setFeedRevision((n) => n + 1)}
      />
    ) : null;
  const personalMessagesSection = !asAdmin ? (
    <DetailsCard title="Messages">
      <div className="space-y-3 text-sm text-tideline-slate">
        <p>Write to {municipalityLabel} or read replies from the harbormaster.</p>
        <div className="flex flex-wrap items-center gap-2">
          <Link to="/account/messages/office" className={PRIMARY_BTN_CLASS}>
            Write to {municipalityLabel}
          </Link>
          <Link to="/account/messages" className={SECONDARY_BTN_CLASS}>
            Open inbox
          </Link>
        </div>
      </div>
    </DetailsCard>
  ) : null;

  return (
    <DetailsLayout
      stickyHeader={phoneStickyHeader}
      backLink={asAdmin || isPhone ? undefined : back}
      breadcrumb={
        asAdmin
          ? {
              parent: { to: "/console/users", label: "People" },
              current: p.name || "Person",
            }
          : undefined
      }
      banner={
        <div className="space-y-3">
          <StateBannerGroup
            items={banners}
            includeSupportBanner={asAdmin}
            checkedFeatures={["messaging", "permits", "waitlists"]}
            capabilities={capabilities}
          />
          {needsAttentionCard}
        </div>
      }
      factsBox={
        <FactsBox
          ariaLabel={overviewLabel}
          title={p.name || (asAdmin ? "Person" : "My account")}
          subtitle={a ? (a.role === "admin" ? "Admin" : "Customer") : "My account"}
          photo={
            <div className="w-fit">
              {asAdmin ? (
                <PersonAvatar
                  name={p.name}
                  photoUrl={personPhotoUrl("admin", id, a?.photoUpdatedAt)}
                  brand={TIDELINE_COLORS.abyss}
                  size="md"
                />
              ) : (
                <PersonPhotoPicker size="md" />
              )}
            </div>
          }
          contacts={contacts}
          facts={facts}
          statusGlyphs={statusGlyphs}
          headerActions={headerActions}
          summarySlot={
            waitlists.length > 0 ? (
              <div className="flex flex-wrap items-center gap-2 pt-1" aria-label="Waitlist positions">
                <span className="text-xs font-medium uppercase tracking-wide text-tideline-muted">Waitlists</span>
                {waitlists.map((w) => {
                  const rank = waitlistRank(w.position, w.size);
                  const offered = w.status === "offered";
                  return (
                    <Link
                      key={w.key}
                      to={w.href}
                      className={`inline-flex max-w-full items-center gap-1.5 rounded-full border px-2.5 py-1 text-xs font-medium tideline-tabular transition-colors hover:bg-tideline-fog focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta ${
                        offered
                          ? "border-tideline-magenta/40 bg-tideline-paper text-tideline-magenta"
                          : "border-tideline-line bg-tideline-paper text-tideline-abyss"
                      }`}
                    >
                      <StateGlyph
                        state={offered ? "offered" : "open"}
                        label={w.permitTypeName}
                        size="sm"
                        className="min-w-0 truncate"
                      />
                      {rank && (
                        <>
                          <span aria-hidden="true">·</span>
                          <span className="shrink-0 font-semibold tideline-mono">{rank}</span>
                        </>
                      )}
                      {offered && <span className="shrink-0">· Offered</span>}
                    </Link>
                  );
                })}
              </div>
            ) : undefined
          }
        />
      }
      left={
        isPhone ? undefined : (
          <>
            {a && <PersonContactSection user={a} onChange={handleUpdatedAdminUser} />}
            {a?.role === "admin" && <MemberPermissionsSection userId={a.id} />}
            {profileSection}
            {vesselsSection}
            {insuranceSection}
            {documentsSection}
          </>
        )
      }
      right={
        isPhone ? undefined : (
          <>
            {permitsSection}
            {billingSection}
            {personComposerSection}
            {asAdmin && <Logbook key={id} scope={{ kind: "person", id }} refreshKey={feedRevision || undefined} />}
          </>
        )
      }
    >
      {isPhone && (
        <div className="space-y-4">
          <div
            role="tablist"
            aria-label="Person sections"
            onKeyDown={handlePhoneTabKeyDown}
            className="grid grid-cols-3 gap-1 rounded-xl border border-tideline-line bg-tideline-paper p-1"
          >
            {phoneTabs.map((t, idx) => {
              const active = phoneTab === t.key;
              return (
                <button
                  key={t.key}
                  id={`person-tab-${t.key}`}
                  ref={(el) => { phoneTabRefs.current[idx] = el; }}
                  type="button"
                  role="tab"
                  aria-selected={active}
                  aria-controls={`person-panel-${t.key}`}
                  tabIndex={active ? 0 : -1}
                  onClick={() => setPhoneTab(t.key)}
                  className={`inline-flex min-h-11 items-center justify-center gap-1.5 rounded-lg px-2 text-xs font-semibold transition-colors focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta motion-reduce:transition-none ${
                    active ? "bg-tideline-abyss text-white" : "text-tideline-slate hover:text-tideline-abyss"
                  }`}
                >
                  <span>{t.label}</span>
                  {t.key === "logbook" && urgentItems.some((item) => item.priority === 3) && (
                    <span className="h-2 w-2 rounded-full bg-tideline-magenta" aria-hidden="true" />
                  )}
                </button>
              );
            })}
          </div>

          <div
            role="tabpanel"
            id={`person-panel-${phoneTab}`}
            aria-labelledby={`person-tab-${phoneTab}`}
            className="space-y-5"
          >
            {phoneTab === "overview" && (
              <>
                {permitsSection}
                {billingSection}
              </>
            )}
            {phoneTab === "logbook" &&
              (asAdmin ? (
                <>
                  {personComposerSection}
                  <Logbook key={id} scope={{ kind: "person", id }} refreshKey={feedRevision || undefined} />
                </>
              ) : (
                personalMessagesSection
              ))}
            {phoneTab === "details" && (
              <>
                {a && <PersonContactSection user={a} onChange={handleUpdatedAdminUser} />}
                {a?.role === "admin" && <MemberPermissionsSection userId={a.id} />}
                {profileSection}
                {vesselsSection}
                {insuranceSection}
                {documentsSection}
              </>
            )}
          </div>
        </div>
      )}

      <footer
        aria-label="Viewer role"
        className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-tideline-line bg-tideline-paper px-4 py-2.5 text-xs text-tideline-slate"
      >
        <span>
          Seen as <strong className="font-semibold text-tideline-abyss">{viewerRoleLabel}</strong> ·{" "}
          <span>{municipalityLabel}</span>
        </span>
        <div className="flex flex-wrap items-center gap-1.5" aria-label="Viewer permissions">
          {viewerPermissions.map((perm) => (
            <span
              key={perm}
              className="rounded-full border border-tideline-line bg-tideline-fog px-2.5 py-0.5 text-xs text-tideline-slate"
            >
              {perm}
            </span>
          ))}
        </div>
      </footer>

      {confirmBlock && a && (
        <BlockPersonDialog
          name={p.name}
          onClose={() => setConfirmBlock(false)}
          onConfirm={() => {
            setConfirmBlock(false);
            void setStatus("deactivate");
          }}
        />
      )}
    </DetailsLayout>
  );
}

// WaitlistRowNote shows the authoritative position on offered cards (waitlisted cards state it
// in Next) and the waiting-since date when recorded. Missing historical dates stay omitted.
function WaitlistRowNote({ record: r }: { record: HMRecord }) {
  if (r.statusKind !== "application" || (r.status !== "waitlisted" && r.status !== "offered")) {
    return null;
  }
  const rank = r.status === "offered" ? waitlistRank(r.waitlistPosition, r.waitlistSize) : null;
  const since = formatWaitingSince(r.waitlistedAt);
  if (!rank && !since) return null;
  return (
    <div className="mt-1 tideline-tabular text-xs text-tideline-muted">
      {rank && (
        <span>
          Waitlist <span className="tideline-mono">{rank}</span>
        </span>
      )}
      {rank && since && <span aria-hidden="true"> · </span>}
      {since && (
        <span>
          Waiting since <time dateTime={r.waitlistedAt ?? undefined}>{since}</time>
        </span>
      )}
    </div>
  );
}

// YearField is a small four-digit year box. Anything shorter than four digits keeps every year,
// so the list does not jump while the person is still typing.
function YearField({ label, value, onChange }: { label: string; value: string; onChange: (y: string) => void }) {
  return (
    <label className="text-xs text-tideline-slate">
      <span className="block">{label}</span>
      <input
        inputMode="numeric"
        maxLength={4}
        placeholder="YYYY"
        value={value}
        onChange={(e) => onChange(e.target.value.replace(/\D/g, "").slice(0, 4))}
        className="tideline-tabular min-h-11 w-20 rounded-sm border border-tideline-line bg-tideline-paper px-2 py-1 text-sm text-tideline-abyss sm:min-h-0"
      />
    </label>
  );
}
