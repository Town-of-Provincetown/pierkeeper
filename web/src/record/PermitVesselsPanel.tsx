import { useCallback, useEffect, useState } from "react";
import type { components } from "@harbor/core";
import { api } from "../auth/csrf";
import { serverMessage } from "../lib/apiCall";
import { Button } from "../ui/Button";
import { Card } from "../ui/Card";

type PermitView = components["schemas"]["PermitView"];
type PermitVessel = components["schemas"]["PermitVessel"];
type VesselOption = { id: string; name: string; vesselTypeName?: string | null; lengthFt?: number | null };

const STATUS_LABELS: Record<PermitVessel["status"], string> = {
  approved: "Approved",
  pending_approval: "Pending approval",
  rejected: "Rejected",
  removed: "Removed",
};

const STATUS_BADGE: Record<PermitVessel["status"], string> = {
  approved: "bg-emerald-50 text-emerald-800 border-emerald-200",
  pending_approval: "bg-amber-50 text-amber-800 border-amber-200",
  rejected: "bg-rose-50 text-rose-800 border-rose-200",
  removed: "bg-slate-100 text-slate-600 border-slate-200",
};

/**
 * PermitVesselsPanel displays vessels linked to a mooring permit and lets
 * the holder or Admin request adding another vessel, with Admin approval,
 * rejection, and removal controls.
 */
export function PermitVesselsPanel({
  view,
  asAdmin,
  viewerIsHolder,
  brand,
  onChanged,
}: {
  view: PermitView;
  asAdmin: boolean;
  viewerIsHolder: boolean;
  brand: string;
  onChanged: () => Promise<void> | void;
}) {
  const permitId = view.permitId;
  const vessels = view.vessels ?? [];
  const isMooringPermit = view.location?.kind === "mooring" || vessels.length > 0;
  const canRequest = view.phase === "granted" && view.status === "active" && (asAdmin || viewerIsHolder);

  const [options, setOptions] = useState<VesselOption[]>([]);
  const [selectedVesselId, setSelectedVesselId] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const loadVesselOptions = useCallback(async () => {
    if (!canRequest || !permitId) return;
    if (asAdmin) {
      const res = await api.GET("/admin/vessels");
      if (res.data) {
        setOptions(
          res.data.map((v) => ({
            id: v.id,
            name: v.name,
            vesselTypeName: v.typeName ?? null,
            lengthFt: v.lengthFt ?? null,
          })),
        );
      }
    } else {
      const res = await api.GET("/vessels/mine");
      if (res.data) {
        setOptions(
          res.data.map((v) => ({
            id: v.id,
            name: v.name,
            vesselTypeName: v.typeName ?? null,
            lengthFt: v.lengthFt ?? null,
          })),
        );
      }
    }
  }, [asAdmin, canRequest, permitId]);

  useEffect(() => {
    void loadVesselOptions();
  }, [loadVesselOptions]);

  if (view.phase !== "granted" || !permitId || !isMooringPermit) {
    return null;
  }

  const linkedIds = new Set(
    vessels.filter((v) => v.status === "approved" || v.status === "pending_approval").map((v) => v.vesselId),
  );
  const availableOptions = options.filter((o) => !linkedIds.has(o.id));

  async function requestAdd() {
    if (!permitId || !selectedVesselId) return;
    setBusy(true);
    setError(null);
    const res = await api.POST("/permits/{id}/vessels", {
      params: { path: { id: permitId } },
      body: { vesselId: selectedVesselId },
    });
    setBusy(false);
    if (!res.response.ok) {
      setError(serverMessage(res.error) ?? "Could not request adding this vessel.");
      return;
    }
    setSelectedVesselId("");
    await onChanged();
  }

  async function approve(linkId: string) {
    if (!permitId) return;
    setBusy(true);
    setError(null);
    const res = await api.POST("/admin/permits/{id}/vessels/{linkId}/approve", {
      params: { path: { id: permitId, linkId } },
    });
    setBusy(false);
    if (!res.response.ok) {
      setError(serverMessage(res.error) ?? "Could not approve this vessel.");
      return;
    }
    await onChanged();
  }

  async function reject(linkId: string) {
    if (!permitId) return;
    setBusy(true);
    setError(null);
    const res = await api.POST("/admin/permits/{id}/vessels/{linkId}/reject", {
      params: { path: { id: permitId, linkId } },
      body: {},
    });
    setBusy(false);
    if (!res.response.ok) {
      setError(serverMessage(res.error) ?? "Could not reject this vessel.");
      return;
    }
    await onChanged();
  }

  async function remove(linkId: string) {
    if (!permitId) return;
    setBusy(true);
    setError(null);
    const res = await api.DELETE("/admin/permits/{id}/vessels/{linkId}", {
      params: { path: { id: permitId, linkId } },
    });
    setBusy(false);
    if (!res.response.ok) {
      setError(serverMessage(res.error) ?? "Could not remove this vessel.");
      return;
    }
    await onChanged();
  }

  return (
    <Card className="p-4 mb-6 space-y-3">
      <div className="flex flex-wrap items-baseline justify-between gap-2">
        <h2 className="text-sm font-semibold text-slate-700">Linked vessels</h2>
        {view.effectiveMaxLoaFt != null && (
          <span className="text-xs text-slate-500">
            Largest approved LOA: <strong>{view.effectiveMaxLoaFt} ft</strong>
          </span>
        )}
      </div>
      <p className="text-xs text-slate-500">
        The largest approved vessel sets the mooring swing circle and per-foot fees. Every vessel addition requires Admin approval.
      </p>

      {error && (
        <div role="alert" className="rounded-sm border border-rose-200 bg-rose-50 px-3 py-2 text-xs text-rose-800">
          {error}
        </div>
      )}

      {vessels.length === 0 ? (
        <div className="text-xs text-slate-500">No vessels linked to this permit yet.</div>
      ) : (
        <ul className="divide-y divide-slate-100">
          {vessels.map((pv) => (
            <li key={pv.id} className="py-2 flex flex-wrap items-center justify-between gap-2">
              <div className="min-w-0">
                <div className="flex flex-wrap items-center gap-2">
                  <span className="text-sm font-medium text-slate-800">{pv.vesselName}</span>
                  {pv.isPrimary && (
                    <span className="rounded-sm bg-slate-100 px-1.5 py-0.5 text-[11px] text-slate-600">Primary</span>
                  )}
                  <span className={`rounded-sm border px-1.5 py-0.5 text-[11px] ${STATUS_BADGE[pv.status]}`}>
                    {STATUS_LABELS[pv.status]}
                  </span>
                </div>
                <div className="text-xs text-slate-500">
                  {[pv.vesselType, pv.vesselLoaFt != null ? `${pv.vesselLoaFt} ft` : null].filter(Boolean).join(" · ")}
                </div>
              </div>
              {asAdmin && (
                <div className="flex items-center gap-1.5 shrink-0">
                  {pv.status === "pending_approval" && (
                    <>
                      <Button size="sm" disabled={busy} onClick={() => void approve(pv.id)}>
                        Approve
                      </Button>
                      <Button size="sm" variant="secondary" disabled={busy} onClick={() => void reject(pv.id)}>
                        Reject
                      </Button>
                    </>
                  )}
                  {pv.status === "approved" && (
                    <Button size="sm" variant="secondary" disabled={busy} onClick={() => void remove(pv.id)}>
                      Remove
                    </Button>
                  )}
                </div>
              )}
            </li>
          ))}
        </ul>
      )}

      {canRequest && (
        <div className="border-t pt-3 flex flex-wrap items-end gap-2">
          <label className="flex-1 min-w-[200px] block text-xs text-slate-600">
            Add vessel to permit
            <select
              aria-label="Add vessel to permit"
              className="w-full min-w-0 border rounded-sm px-2 py-1.5 mt-1 text-sm bg-white"
              value={selectedVesselId}
              onChange={(e) => setSelectedVesselId(e.target.value)}
              disabled={busy}
            >
              <option value="">Choose a vessel…</option>
              {availableOptions.map((o) => (
                <option key={o.id} value={o.id}>
                  {o.name}
                  {o.lengthFt != null ? ` (${o.lengthFt} ft)` : ""}
                </option>
              ))}
            </select>
          </label>
          <Button size="sm" disabled={busy || !selectedVesselId} onClick={() => void requestAdd()}>
            Request vessel
          </Button>
        </div>
      )}
    </Card>
  );
}
