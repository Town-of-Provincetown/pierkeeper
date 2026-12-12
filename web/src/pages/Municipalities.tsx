import { useCallback, useEffect, useMemo, useState } from "react";
import { Link, useNavigate } from "react-router";
import type { components } from "@harbor/core";
import { usePageTitle } from "../usePageTitle";
import { api } from "../auth/csrf";
import { useFlash } from "../flash/FlashProvider";
import { apiCall, serverMessage } from "../lib/apiCall";
import { appHost } from "../lib/appBase";
import { useFrameTowns } from "../map/MapFrame";
import { ContextLink } from "../tenant/ContextLink";
import {
  AUTHORITY_CARD_CLASS,
  AUTHORITY_LINK_CLASS,
  AUTHORITY_PRIMARY_BUTTON_CLASS,
  AUTHORITY_SELECT_CLASS,
  AUTHORITY_SURFACE_CLASS,
  AuthorityActiveBadge,
  HiddenTownBadge,
  ResearchStatusBadge,
  TierBadge,
} from "../authorities/AuthorityBadges";
import { RESEARCH_STATUS_OPTIONS } from "../authorities/factFormat";
import { Button } from "../ui/Button";
import { PageShell } from "../ui/PageShell";
import { TextField } from "../ui/TextField";

// Platform console (apex, super-admin): list all New England towns and activate Authorities.
type AuthorityTown = components["schemas"]["AuthorityTown"];
type AuthorityResearchStatus = components["schemas"]["AuthorityResearchStatus"];

export default function Municipalities() {
  usePageTitle("Authority");
  const navigate = useNavigate();
  const flash = useFlash();
  const { refreshTowns } = useFrameTowns();
  const [deployment, setDeployment] = useState("");
  const [rows, setRows] = useState<AuthorityTown[]>([]);
  const [loading, setLoading] = useState(true);
  const [query, setQuery] = useState("");
  const [researchStatus, setResearchStatus] = useState<"" | AuthorityResearchStatus>("");
  const [primaryColor, setPrimaryColor] = useState("#0ea5e9");
  const [activatingGeoid, setActivatingGeoid] = useState<string | null>(null);

  const load = useCallback(async () => {
    const { data, response } = await api.GET("/admin/authorities", {
      params: researchStatus ? { query: { researchStatus } } : undefined,
    });
    if (response.ok && data) {
      setDeployment(response.headers?.get?.("X-PierKeeper-Deployment") ?? "");
      setRows(data);
    }
    setLoading(false);
  }, [researchStatus]);

  useEffect(() => {
    void load();
  }, [load]);

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase();
    if (!q) return rows;
    return rows.filter((row) => {
      const label = `${row.name}, ${row.state}`.toLowerCase();
      const plain = `${row.name} ${row.state}`.toLowerCase();
      return (
        row.name.toLowerCase().includes(q) ||
        row.state.toLowerCase().includes(q) ||
        label.includes(q) ||
        plain.includes(q) ||
        row.suggestedSlug.toLowerCase().includes(q) ||
        (row.authorityName ?? "").toLowerCase().includes(q) ||
        (row.authoritySlug ?? "").toLowerCase().includes(q)
      );
    });
  }, [rows, query]);

  async function activate(row: AuthorityTown) {
    setActivatingGeoid(row.geoid);
    try {
      await apiCall(
        () =>
          api.POST("/admin/authorities/activate", {
            body: { townGeoid: row.geoid, primaryColor },
          }),
        {
          flash,
          success: "Authority activated.",
          onError: (status, body) => {
            void load();
            const message =
              serverMessage(body) ??
              (status === 409
                ? "This town already has an active Authority."
                : "Something went wrong. Please try again.");
            flash.error(message);
            return true;
          },
          onSuccess: (detail) => {
            refreshTowns();
            if (detail) {
              navigate(`/console/authorities/${detail.slug}`);
            } else {
              void load();
            }
          },
        },
      );
    } finally {
      setActivatingGeoid(null);
    }
  }

  return (
    <div className={AUTHORITY_SURFACE_CLASS}>
      <PageShell
        title="Authority"
        subtitle="Activate and manage Authorities on PierKeeper."
        maxWidth="max-w-none"
        actions={
          <Link
            to="/console/authorities/compare"
            className="inline-flex items-center rounded-lg border border-tideline-line bg-tideline-paper px-3 py-1.5 text-sm font-medium text-tideline-abyss transition-colors hover:bg-tideline-fog focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta"
          >
            Compare facts
          </Link>
        }
      >
        {deployment && <p className="mb-3 break-all text-xs text-tideline-abyss">{deployment}</p>}
        <div className={`mb-4 flex flex-col gap-3 p-4 sm:flex-row sm:flex-wrap sm:items-end sm:gap-4 ${AUTHORITY_CARD_CLASS}`}>
          <div className="w-full sm:min-w-[16rem] sm:flex-1">
            <TextField
              label="Search towns"
              id="authority-search"
              type="search"
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              placeholder="Search by town, state, or slug…"
            />
          </div>
          <label className="block w-full sm:w-auto">
            <span className="mb-1 block text-sm font-medium text-tideline-slate">Research status</span>
            <select
              aria-label="Research status"
              value={researchStatus}
              onChange={(e) => setResearchStatus(e.target.value as "" | AuthorityResearchStatus)}
              className={`w-full sm:w-auto ${AUTHORITY_SELECT_CLASS}`}
            >
              <option value="">All statuses</option>
              {RESEARCH_STATUS_OPTIONS.map((opt) => (
                <option key={opt.value} value={opt.value}>
                  {opt.label}
                </option>
              ))}
            </select>
          </label>
          <label className="block">
            <span className="mb-1 block text-sm font-medium text-tideline-slate">Brand color</span>
            <input
              type="color"
              aria-label="Brand color"
              className="h-10 w-20 rounded-lg border border-tideline-line bg-tideline-paper p-0.5"
              value={primaryColor}
              onChange={(e) => setPrimaryColor(e.target.value)}
            />
          </label>
          <div className="tideline-tabular pb-2 text-sm text-tideline-muted">
            Showing {filtered.length} of {rows.length} towns
          </div>
        </div>

        <div className={`overflow-x-auto ${AUTHORITY_CARD_CLASS}`}>
          <table className="min-w-full divide-y divide-tideline-line text-left text-sm">
            <thead className="bg-tideline-deep text-xs font-semibold uppercase tracking-wide text-tideline-muted">
              <tr>
                <th scope="col" className="px-4 py-3">Town</th>
                <th scope="col" className="px-4 py-3">Address</th>
                <th scope="col" className="px-4 py-3">Status</th>
                <th scope="col" className="px-4 py-3">Research</th>
                <th scope="col" className="px-4 py-3 text-right">Action</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-tideline-line">
              {filtered.map((row) => {
                const townLabel = `${row.name}, ${row.state}`;
                const displayTitle =
                  row.active && row.authorityName && row.authorityName !== row.name
                    ? row.authorityName
                    : townLabel;
                const slug = row.authoritySlug;
                const detailSlug = row.active && slug ? slug : row.suggestedSlug;
                const tierLabel = `${(row.tier ?? "free").charAt(0).toUpperCase()}${(row.tier ?? "free").slice(1)}`;
                return (
                  <tr key={row.geoid} className="transition-colors hover:bg-tideline-fog/60">
                    <td className="px-4 py-3">
                      <div className="flex items-center gap-3">
                        <span
                          className="inline-block h-3 w-3 shrink-0 rounded-full border border-tideline-line"
                          style={{ background: row.active ? (row.primaryColor ?? "#0ea5e9") : "#D9E0E0" }}
                        />
                        <div className="min-w-0">
                          <Link
                            to={`/console/authorities/${detailSlug}`}
                            className={AUTHORITY_LINK_CLASS}
                          >
                            {displayTitle}
                          </Link>
                          {row.active && row.authorityName && row.authorityName !== row.name && (
                            <div className="text-xs text-tideline-muted">{townLabel}</div>
                          )}
                        </div>
                      </div>
                    </td>
                    <td className="px-4 py-3 text-tideline-slate">
                      {row.active && slug ? (
                        <ContextLink
                          href={`/${slug}`}
                          className="tideline-mono text-xs text-tideline-slate hover:text-tideline-abyss hover:underline"
                        >
                          {appHost()}/{slug}
                        </ContextLink>
                      ) : (
                        <span className="tideline-mono text-xs text-tideline-muted">{row.suggestedSlug}</span>
                      )}
                    </td>
                    <td className="px-4 py-3">
                      <div className="flex flex-wrap items-center gap-2">
                        <AuthorityActiveBadge active={!!row.active} />
                        <TierBadge label={tierLabel} />
                        {row.hidden && <HiddenTownBadge />}
                      </div>
                    </td>
                    <td className="px-4 py-3">
                      <ResearchStatusBadge
                        status={row.researchStatus}
                        needsReviewCount={row.needsReviewCount ?? 0}
                      />
                    </td>
                    <td className="px-4 py-3 text-right">
                      {row.active && slug ? (
                        <Link
                          to={`/console/authorities/${slug}`}
                          className="text-sm font-medium text-tideline-abyss hover:text-tideline-magenta hover:underline"
                        >
                          Manage
                        </Link>
                      ) : (
                        <div className="flex items-center justify-end gap-3">
                          <Link
                            to={`/console/authorities/${row.suggestedSlug}`}
                            className="text-sm font-medium text-tideline-slate hover:text-tideline-abyss hover:underline"
                          >
                            Review
                          </Link>
                          <Button
                            type="button"
                            size="sm"
                            aria-label={`Activate ${townLabel}`}
                            disabled={activatingGeoid !== null}
                            onClick={() => void activate(row)}
                            className={AUTHORITY_PRIMARY_BUTTON_CLASS}
                          >
                            {activatingGeoid === row.geoid ? "Activating…" : "Activate"}
                          </Button>
                        </div>
                      )}
                    </td>
                  </tr>
                );
              })}
              {!loading && filtered.length === 0 && (
                <tr>
                  <td colSpan={5} className="px-4 py-6 text-center text-sm text-tideline-muted">
                    {rows.length === 0 ? "No towns found." : "No towns match your search."}
                  </td>
                </tr>
              )}
            </tbody>
          </table>
        </div>
      </PageShell>
    </div>
  );
}
