import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useNavigate, useParams } from "react-router";
import type { components } from "@harbor/core";
import { usePageTitle } from "../usePageTitle";
import { useAuth } from "../auth/AuthProvider";
import { api } from "../auth/csrf";
import {
  AUTHORITY_CARD_CLASS,
  AUTHORITY_PRIMARY_BUTTON_CLASS,
  AUTHORITY_SECONDARY_BUTTON_CLASS,
  AUTHORITY_SURFACE_CLASS,
  AuthorityActiveBadge,
  CoastalBadge,
  ResearchStatusBadge,
  TierBadge,
} from "../authorities/AuthorityBadges";
import { AuthorityBottomDrawer } from "../authorities/AuthorityBottomDrawer";
import type { AuthorityLogoState } from "../authorities/AuthorityLogoCard";
import { type FactEditorPayload } from "../authorities/FactEditor";
import {
  LEFT_RAIL_GROUPS,
  RIGHT_RAIL_GROUPS,
  valuesEqual,
  type AuthorityFactDetail,
  type AuthorityFieldGroup,
} from "../authorities/factFormat";
import { SuggestionRail } from "../authorities/SuggestionRail";
import { TownSheetPreview, type DragState } from "../authorities/TownSheetPreview";
import { useFlash } from "../flash/FlashProvider";
import { apiCall, serverMessage } from "../lib/apiCall";
import { appHost } from "../lib/appBase";
import { formatMoment, money } from "../lib/format";
import { useFrameTowns } from "../map/MapFrame";
import { ContextLink } from "../tenant/ContextLink";
import { Button } from "../ui/Button";
import { PageShell } from "../ui/PageShell";

type Workspace = components["schemas"]["AuthorityResearchWorkspace"];
type Detail = components["schemas"]["MunicipalityDetail"];
type AuthoritySourcesResponse = components["schemas"]["AuthoritySourcesResponse"];
type AuthorityResearchState = components["schemas"]["AuthorityResearchState"];
type ResearchSettings = components["schemas"]["ResearchSettings"];

export default function Municipality() {
  usePageTitle("Authority");
  const { slug = "" } = useParams();
  const navigate = useNavigate();
  const flash = useFlash();
  const { me } = useAuth();
  const { refreshTowns } = useFrameTowns();

  const [ws, setWs] = useState<Workspace | null>(null);
  const [loading, setLoading] = useState(true);
  const [notFound, setNotFound] = useState(false);

  // Drag-and-drop & filter state
  const [dragItem, setDragItem] = useState<DragState>(null);
  const [changedOnly, setChangedOnly] = useState(false);

  // Header actions state
  const [bulkBusy, setBulkBusy] = useState(false);
  const [requestingResearch, setRequestingResearch] = useState(false);
  const [activateOpen, setActivateOpen] = useState(false);
  const [activateColor, setActivateColor] = useState("#0ea5e9");
  const [activating, setActivating] = useState(false);

  // Tracked sources drawer state (#426)
  const [researchState, setResearchState] = useState<AuthorityResearchState | null>(null);
  const [sourcesOpen, setSourcesOpen] = useState(false);
  const [sourcesLoading, setSourcesLoading] = useState(false);
  const [sourcesError, setSourcesError] = useState<string | null>(null);
  const [sourcesData, setSourcesData] = useState<AuthoritySourcesResponse | null>(null);

  const loadWorkspace = useCallback(async () => {
    const res = await api.GET("/admin/authorities/{slug}/research", {
      params: { path: { slug } },
    });
    if (res.response.status === 404 || !res.response.ok || !res.data) {
      setNotFound(true);
      setLoading(false);
      return;
    }
    setWs(res.data);
    setResearchState(res.data.authority.researchState ?? null);
    setNotFound(false);
    setLoading(false);
  }, [slug]);

  const loadSources = useCallback(async () => {
    setSourcesLoading(true);
    setSourcesError(null);
    try {
      const res = await api.GET("/admin/authorities/{slug}/sources", {
        params: { path: { slug } },
      });
      if (!res.response.ok || !res.data) {
        setSourcesError(serverMessage(res.error) ?? "Could not load tracked sources.");
        return;
      }
      setSourcesData(res.data);
      setResearchState(res.data.state);
    } catch {
      setSourcesError("Could not load tracked sources.");
    } finally {
      setSourcesLoading(false);
    }
  }, [slug]);

  const prevSlugRef = useRef(slug);
  useEffect(() => {
    if (prevSlugRef.current !== slug) {
      prevSlugRef.current = slug;
      setWs(null);
      setLoading(true);
      setNotFound(false);
      setDragItem(null);
      setActivateOpen(false);
      setResearchState(null);
      setSourcesOpen(false);
      setSourcesData(null);
      setSourcesError(null);
    }
    void loadWorkspace();
  }, [loadWorkspace, slug]);

  const eligibleBulkCount = useMemo(() => {
    if (!ws) return 0;
    const threshold = ws.settings.autoApproveThreshold;
    const seenSlots = new Set<string>();
    for (const f of ws.proposedFacts) {
      if (
        f.confidence != null &&
        f.confidence >= threshold &&
        f.fieldState === "approved" &&
        (f.sourceKind === "official" || f.sourceKind === "state")
      ) {
        seenSlots.add(`${f.fieldKey}|${f.qualifierKey ?? ""}`);
      }
    }
    return seenSlots.size;
  }, [ws]);

  const filteredProposed = useMemo(() => {
    if (!ws) return [];
    if (!changedOnly) return ws.proposedFacts;
    return ws.proposedFacts.filter(
      (f) => !f.replacesFact || !valuesEqual(f.value, f.replacesFact.value),
    );
  }, [changedOnly, ws]);

  const leftProposed = useMemo(
    () => filteredProposed.filter((f) => LEFT_RAIL_GROUPS.includes(f.groupKey)),
    [filteredProposed],
  );

  const rightProposed = useMemo(
    () => filteredProposed.filter((f) => RIGHT_RAIL_GROUPS.includes(f.groupKey)),
    [filteredProposed],
  );

  async function handleResearchAgain() {
    if (!ws) return;
    setRequestingResearch(true);
    try {
      await apiCall(
        () =>
          api.POST("/admin/authorities/{slug}/research-again", {
            params: { path: { slug: ws.authority.slug } },
          }),
        {
          flash,
          success: "Authority queued for research.",
          onSuccess: (nextState) => {
            if (nextState) {
              setResearchState(nextState);
              setSourcesData((prev) => (prev ? { ...prev, state: nextState } : prev));
            }
            if (sourcesOpen) {
              void loadSources();
            }
            void loadWorkspace();
          },
        },
      );
    } finally {
      setRequestingResearch(false);
    }
  }

  function handleToggleSources() {
    const next = !sourcesOpen;
    setSourcesOpen(next);
    if (next && !sourcesData && !sourcesLoading) {
      void loadSources();
    }
  }

  async function handleBulkApprove() {
    if (!ws) return;
    setBulkBusy(true);
    try {
      await apiCall(
        () =>
          api.POST("/admin/authorities/{slug}/research/facts/bulk-approve", {
            params: { path: { slug: ws.authority.slug } },
            body: { minConfidence: ws.settings.autoApproveThreshold },
          }),
        {
          flash,
          onSuccess: (res) => {
            const count = res?.approvedCount ?? 0;
            flash.success(
              count === 1 ? "Approved 1 fact." : `Approved ${count} facts.`,
            );
            void loadWorkspace();
          },
        },
      );
    } finally {
      setBulkBusy(false);
    }
  }

  async function handleActivate() {
    if (!ws?.authority.townGeoid) return;
    setActivating(true);
    try {
      await apiCall(
        () =>
          api.POST("/admin/authorities/activate", {
            body: {
              townGeoid: ws.authority.townGeoid!,
              primaryColor: activateColor,
            },
          }),
        {
          flash,
          success: "Authority activated.",
          onSuccess: (detail) => {
            refreshTowns();
            setActivateOpen(false);
            if (detail && detail.slug !== slug) {
              navigate(`/console/authorities/${detail.slug}`);
            } else {
              void loadWorkspace();
            }
          },
        },
      );
    } finally {
      setActivating(false);
    }
  }

  async function handleRemoveFact(factId: string) {
    if (!ws) return;
    await apiCall(
      () =>
        api.POST("/admin/authorities/{slug}/research/facts/{id}/decision", {
          params: { path: { slug: ws.authority.slug, id: factId } },
          body: { decision: "reject" },
        }),
      {
        flash,
        success: "Fact removed from town sheet.",
        onSuccess: () => {
          void loadWorkspace();
        },
      },
    );
  }

  async function handleApproveFact(fact: AuthorityFactDetail) {
    if (!ws) return;
    await apiCall(
      () =>
        api.POST("/admin/authorities/{slug}/research/facts/{id}/decision", {
          params: { path: { slug: ws.authority.slug, id: fact.id } },
          body: { decision: "approve" },
        }),
      {
        flash,
        onSuccess: () => {
          if (!fact.replacesFact) {
            flash.success("Fact approved.", {
              action: {
                label: "Undo",
                onClick: () => void handleRemoveFact(fact.id),
              },
            });
          } else {
            flash.success("Fact approved.");
          }
          void loadWorkspace();
        },
      },
    );
  }

  async function handleApproveFactById(factId: string) {
    const found = ws?.proposedFacts.find((f) => f.id === factId);
    if (!found) return;
    await handleApproveFact(found);
  }

  async function handleEditAndApproveFact(
    factId: string,
    payload: FactEditorPayload,
  ): Promise<{ ok: boolean; error?: unknown }> {
    if (!ws) return { ok: false };
    const res = await api.POST("/admin/authorities/{slug}/research/facts/{id}/decision", {
      params: { path: { slug: ws.authority.slug, id: factId } },
      body: {
        decision: "edit_and_approve",
        value: payload.value,
        qualifiers: payload.qualifiers,
        sourceUrl: payload.sourceUrl,
        sourceKind: payload.sourceKind,
        linkedFromUrl: payload.linkedFromUrl ?? null,
        quote: payload.quote,
      },
    });
    if (!res.response.ok) {
      return { ok: false, error: res.error };
    }
    flash.success("Fact updated and approved.");
    await loadWorkspace();
    return { ok: true };
  }

  async function handleRejectFact(factId: string) {
    if (!ws) return;
    await apiCall(
      () =>
        api.POST("/admin/authorities/{slug}/research/facts/{id}/decision", {
          params: { path: { slug: ws.authority.slug, id: factId } },
          body: { decision: "reject" },
        }),
      {
        flash,
        success: "Suggestion rejected.",
        onSuccess: () => {
          void loadWorkspace();
        },
      },
    );
  }

  async function handleAddFact(
    payload: FactEditorPayload,
  ): Promise<{ ok: boolean; error?: unknown }> {
    if (!ws) return { ok: false };
    const res = await api.POST("/admin/authorities/{slug}/research/facts", {
      params: { path: { slug: ws.authority.slug } },
      body: {
        fieldKey: payload.fieldKey,
        value: payload.value,
        qualifiers: payload.qualifiers,
        sourceUrl: payload.sourceUrl,
        sourceKind: payload.sourceKind,
        linkedFromUrl: payload.linkedFromUrl ?? null,
        quote: payload.quote,
      },
    });
    if (!res.response.ok) {
      return { ok: false, error: res.error };
    }
    flash.success("Fact published.");
    await loadWorkspace();
    return { ok: true };
  }

  async function handleEditApprovedFact(
    factId: string,
    payload: FactEditorPayload,
  ): Promise<{ ok: boolean; error?: unknown }> {
    if (!ws) return { ok: false };
    const res = await api.PATCH("/admin/authorities/{slug}/research/facts/{id}", {
      params: { path: { slug: ws.authority.slug, id: factId } },
      body: {
        value: payload.value,
        qualifiers: payload.qualifiers,
        sourceUrl: payload.sourceUrl,
        sourceKind: payload.sourceKind,
        linkedFromUrl: payload.linkedFromUrl ?? null,
        quote: payload.quote,
      },
    });
    if (!res.response.ok) {
      return { ok: false, error: res.error };
    }
    flash.success("Fact saved.");
    await loadWorkspace();
    return { ok: true };
  }

  async function handleReorderGroup(groupKey: AuthorityFieldGroup, factIds: string[]) {
    if (!ws) return;
    await apiCall(
      () =>
        api.PUT("/admin/authorities/{slug}/research/facts/order", {
          params: { path: { slug: ws.authority.slug } },
          body: { groupKey, factIds },
        }),
      {
        flash,
        success: "Order saved.",
        onSuccess: () => {
          void loadWorkspace();
        },
      },
    );
  }

  async function handleDecideField(fieldKey: string, decision: "approve" | "reject") {
    if (!ws) return;
    await apiCall(
      () =>
        api.POST("/admin/authorities/{slug}/research/fields/{id}/decision", {
          params: { path: { slug: ws.authority.slug, id: fieldKey } },
          body: { decision },
        }),
      {
        flash,
        success: decision === "approve" ? "Field approved." : "Field rejected.",
        onSuccess: () => {
          void loadWorkspace();
        },
      },
    );
  }

  function handleMunicipalityChange(next: Detail) {
    setWs((cur) =>
      cur
        ? {
            ...cur,
            municipality: next,
            authority: {
              ...cur.authority,
              name: next.name,
              primaryColor: next.primaryColor,
              logoUrl: cur.logo?.approved?.url ?? null,
              tier: next.tier,
              transactionFeeCents: next.transactionFeeCents,
              features: next.features,
              townGeoid: next.town?.geoid ?? cur.authority.townGeoid,
              townName: next.town?.name ?? cur.authority.townName,
              state: next.town?.state ?? cur.authority.state,
              website: next.town?.website ?? cur.authority.website,
            },
          }
        : cur,
    );
  }

  function handleSettingsUpdated(next: ResearchSettings) {
    setWs((cur) => (cur ? { ...cur, settings: next } : cur));
  }

  function handleTownWebsiteUpdated(website: string | null) {
    setWs((cur) =>
      cur
        ? {
            ...cur,
            authority: { ...cur.authority, website },
          }
        : cur,
    );
  }

  function handleLogoChange(next: AuthorityLogoState) {
    const nextUrl = next.approved?.url ?? null;
    setWs((cur) =>
      cur
        ? {
            ...cur,
            logo: next,
            authority: { ...cur.authority, logoUrl: nextUrl },
            municipality: cur.municipality
              ? { ...cur.municipality, logoUrl: nextUrl }
              : cur.municipality,
          }
        : cur,
    );
    void loadWorkspace();
  }

  if (loading || !ws) {
    return (
      <div className={AUTHORITY_SURFACE_CLASS}>
        <PageShell
          title={notFound ? "Authority not found" : "Authority"}
          breadcrumb={{
            parent: { to: "/console/authorities", label: "Authorities" },
            current: notFound ? slug || "Not found" : slug || "Authority",
            loading: !notFound,
          }}
          maxWidth="max-w-none"
        >
          <p className="py-12 text-center text-tideline-muted">
            {notFound ? "Authority not found." : "Loading…"}
          </p>
        </PageShell>
      </div>
    );
  }

  const { authority } = ws;
  const activeState = sourcesData?.state ?? researchState;
  const thresholdLabel = ws.settings.autoApproveThreshold.toFixed(2);
  const tierSummary = `${(authority.tier ?? "free").charAt(0).toUpperCase()}${(authority.tier ?? "free").slice(1)} · ${money(authority.transactionFeeCents ?? 100)} / tx`;

  return (
    <div className={AUTHORITY_SURFACE_CLASS}>
      <PageShell
        title={authority.name}
        breadcrumb={{
          parent: { to: "/console/authorities", label: "Authorities" },
          current: authority.name,
        }}
        maxWidth="max-w-none"
        actions={
          <div className="flex flex-wrap items-center gap-2">
            {eligibleBulkCount > 0 && (
              <Button
                type="button"
                disabled={bulkBusy}
                className={AUTHORITY_PRIMARY_BUTTON_CLASS}
                onClick={() => void handleBulkApprove()}
              >
                {bulkBusy
                  ? "Approving…"
                  : `Approve ${eligibleBulkCount} at or above ${thresholdLabel}`}
              </Button>
            )}
            {me?.isPlatformAdmin && (
              <Button
                type="button"
                variant="secondary"
                disabled={requestingResearch}
                className={AUTHORITY_SECONDARY_BUTTON_CLASS}
                onClick={() => void handleResearchAgain()}
              >
                {requestingResearch ? "Requesting…" : "Research again"}
              </Button>
            )}
            {authority.active ? (
              <ContextLink
                href={`/${authority.slug}`}
                className="inline-flex items-center rounded-lg border border-tideline-line bg-tideline-paper px-3 py-2 text-sm font-medium text-tideline-abyss transition-colors hover:bg-tideline-fog focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta"
              >
                Open town chart →
              </ContextLink>
            ) : (
              authority.townGeoid && (
                <Button
                  type="button"
                  className={AUTHORITY_PRIMARY_BUTTON_CLASS}
                  onClick={() => setActivateOpen((v) => !v)}
                >
                  Activate Authority
                </Button>
              )
            )}
          </div>
        }
      >
        {/* Compact metadata + status badges */}
        <div className={`mb-4 space-y-2.5 p-3.5 sm:p-4 ${AUTHORITY_CARD_CLASS}`}>
          <div className="flex flex-wrap items-center gap-2">
            {authority.primaryColor && (
              <span
                aria-hidden="true"
                className="inline-block h-3.5 w-3.5 shrink-0 rounded-full border border-tideline-line"
                style={{ background: authority.primaryColor }}
              />
            )}
            <AuthorityActiveBadge active={authority.active} />
            <TierBadge label={tierSummary} />
            {authority.coastal && <CoastalBadge />}
            <ResearchStatusBadge
              status={authority.researchStatus}
              needsReviewCount={authority.needsReviewCount}
            />
          </div>

          <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-xs text-tideline-slate">
            <span>
              slug:{" "}
              <span className="tideline-mono text-tideline-abyss">{authority.slug}</span>
            </span>
            {authority.townGeoid && (
              <span className="tideline-mono text-tideline-abyss">
                GEOID: {authority.townGeoid}
              </span>
            )}
            <span className="tideline-tabular">
              Last researched:{" "}
              {authority.lastResearchedAt ? formatMoment(authority.lastResearchedAt) : "Never"}
            </span>
            {authority.active && (
              <span>
                Address:{" "}
                <ContextLink
                  href={`/${authority.slug}`}
                  className="tideline-mono text-tideline-abyss hover:text-tideline-magenta hover:underline"
                >
                  {appHost()}/{authority.slug}
                </ContextLink>
              </span>
            )}
          </div>

          {activateOpen && !authority.active && authority.townGeoid && (
            <div className="mt-2 flex flex-wrap items-end gap-3 rounded-xl border border-tideline-line bg-tideline-deep p-3">
              <label className="block">
                <span className="mb-1 block text-xs font-medium text-tideline-slate">Brand color</span>
                <input
                  type="color"
                  aria-label="Activation brand color"
                  value={activateColor}
                  onChange={(e) => setActivateColor(e.target.value)}
                  className="h-9 w-16 rounded-lg border border-tideline-line bg-tideline-paper p-0.5"
                />
              </label>
              <Button
                type="button"
                size="sm"
                disabled={activating}
                className={AUTHORITY_PRIMARY_BUTTON_CLASS}
                onClick={() => void handleActivate()}
              >
                {activating ? "Activating…" : "Confirm activation"}
              </Button>
              <Button
                type="button"
                variant="secondary"
                size="sm"
                disabled={activating}
                className={AUTHORITY_SECONDARY_BUTTON_CLASS}
                onClick={() => setActivateOpen(false)}
              >
                Cancel
              </Button>
            </div>
          )}
        </div>

        {/* Three-column workspace: Left Rail | Town Sheet Preview | Right Rail */}
        <div className="grid grid-cols-1 items-start gap-4 xl:grid-cols-[minmax(0,1fr)_minmax(18.5rem,25rem)_minmax(0,1fr)]">
          <SuggestionRail
            title="Moorings, slips & transient"
            className="order-2 xl:order-1"
            proposedFacts={leftProposed}
            proposedFields={ws.proposedFields}
            allFields={ws.fields}
            dragItem={dragItem}
            onSetDragItem={setDragItem}
            onApproveFact={handleApproveFact}
            onEditAndApproveFact={handleEditAndApproveFact}
            onRejectFact={handleRejectFact}
            onRemoveApprovedFact={handleRemoveFact}
            onDecideField={handleDecideField}
          />

          <TownSheetPreview
            className="order-first xl:order-2 xl:sticky xl:top-4"
            authority={authority}
            approvedFacts={ws.approvedFacts}
            fields={ws.fields}
            dragItem={dragItem}
            onSetDragItem={setDragItem}
            onApproveProposed={handleApproveFactById}
            onAddFact={handleAddFact}
            onEditApproved={handleEditApprovedFact}
            onRemoveApproved={handleRemoveFact}
            onReorderGroup={handleReorderGroup}
          />

          <SuggestionRail
            title="Office, ramp & links"
            className="order-3"
            proposedFacts={rightProposed}
            allFields={ws.fields}
            dragItem={dragItem}
            onSetDragItem={setDragItem}
            onApproveFact={handleApproveFact}
            onEditAndApproveFact={handleEditAndApproveFact}
            onRejectFact={handleRejectFact}
            onRemoveApprovedFact={handleRemoveFact}
            changedOnly={changedOnly}
            onToggleChangedOnly={setChangedOnly}
            showChangedToggle
          />
        </div>

        {/* 4-panel collapsible bottom drawer (collapsed by default) */}
        <AuthorityBottomDrawer
          slug={authority.slug}
          authority={authority}
          municipality={ws.municipality ?? null}
          logo={ws.logo ?? null}
          onMunicipalityChange={handleMunicipalityChange}
          onLogoChange={handleLogoChange}
          sourcesOpen={sourcesOpen}
          sourcesLoading={sourcesLoading}
          sourcesError={sourcesError}
          sourcesData={sourcesData}
          activeState={activeState}
          onToggleSources={handleToggleSources}
          onRetrySources={() => void loadSources()}
          settings={ws.settings}
          onSettingsUpdated={handleSettingsUpdated}
          auditLog={ws.auditLog}
          onTownWebsiteUpdated={handleTownWebsiteUpdated}
        />
      </PageShell>
    </div>
  );
}
