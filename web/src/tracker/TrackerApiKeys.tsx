import { useEffect, useState, type FormEvent } from "react";
import type { components } from "@harbor/core";
import { usePageTitle } from "../usePageTitle";
import { api } from "../auth/csrf";
import { useFlash } from "../flash/FlashProvider";
import { apiCall, serverField, serverMessage } from "../lib/apiCall";
import { FieldError, useFormErrors } from "../lib/formErrors";
import { formatMoment } from "../lib/format";
import { apiUrl } from "../lib/appBase";
import { StateGlyph } from "../tideline/StateGlyph";
import { PageShell } from "../ui/PageShell";
import { Button } from "../ui/Button";
import { TextField } from "../ui/TextField";
import {
  KEY_SCOPES,
  ScopeBadge,
  selectClass,
  tidelineCardClass,
  tidelinePrimaryButtonClass,
  tidelineSecondaryButtonClass,
  tidelineSurfaceClass,
  type TrackerApiKeyScope,
} from "./shared";

type ApiKey = components["schemas"]["TrackerApiKey"];

// Agent API keys (#305, #314, #423). A super user creates a key with a scope (tracker or
// research) and revokes it. The page shows a new key one time: the server keeps only its hash.
export default function TrackerApiKeys() {
  usePageTitle("Agent API keys");
  const flash = useFlash();
  const fe = useFormErrors();
  const [keys, setKeys] = useState<ApiKey[] | null>(null);
  const [name, setName] = useState("");
  const [scope, setScope] = useState<TrackerApiKeyScope>("tracker");
  const [busy, setBusy] = useState(false);
  const [fresh, setFresh] = useState<{ name: string; scope: TrackerApiKeyScope; token: string } | null>(null);
  const [copied, setCopied] = useState(false);

  const load = async () => {
    const { data } = await api.GET("/admin/tracker/api-keys");
    setKeys(data ?? []);
  };
  useEffect(() => {
    void load();
  }, []);

  async function create(e: FormEvent) {
    e.preventDefault();
    fe.clearAll();
    if (!name.trim()) {
      fe.setFieldError("name", "Enter a name for the key, for example the name of the agent.");
      return;
    }
    setBusy(true);
    await apiCall(() => api.POST("/admin/tracker/api-keys", { body: { name: name.trim(), scope } }), {
      flash,
      success: "Key created. Copy it now.",
      onSuccess: (data) => {
        if (!data) return;
        setFresh({ name: data.key.name, scope: data.key.scope, token: data.token });
        setCopied(false);
        setName("");
        setScope("tracker");
        setKeys((cur) => [data.key, ...(cur ?? [])]);
      },
      onError: (_status, err) => {
        const field = serverField(err);
        if (field) fe.setFieldError(field, serverMessage(err) ?? "Check this field.");
        return false;
      },
    });
    setBusy(false);
  }

  async function revoke(k: ApiKey) {
    if (!window.confirm(`Revoke the key "${k.name}"? An agent that uses it stops at once.`)) return;
    await apiCall(() => api.POST("/admin/tracker/api-keys/{id}/revoke", { params: { path: { id: k.id } } }), {
      flash,
      success: `Key "${k.name}" revoked.`,
      onSuccess: () => void load(),
    });
  }

  async function copy() {
    if (!fresh) return;
    try {
      await navigator.clipboard.writeText(fresh.token);
      setCopied(true);
    } catch {
      flash.error("The browser did not copy the key. Select the key and copy it.");
    }
  }

  const freshApiBase = fresh?.scope === "research" ? apiUrl("/research/") : apiUrl("/tracker/items");

  return (
    <PageShell title="Agent API keys" backLink={{ to: "/console/tracker", label: "Tracker" }} maxWidth="max-w-none"
      subtitle="An agent uses a key to open the tracker API or the research API. Each key gives no other access.">
      <div className={tidelineSurfaceClass}>
        {fresh && (
          <section aria-label="New key" className="mb-4 rounded-xl border border-tideline-magenta bg-tideline-paper p-4">
            <div className="mb-1.5 flex flex-wrap items-center gap-2">
              <StateGlyph state="asked_for" label="Copy key now" size="sm" />
              <ScopeBadge scope={fresh.scope} />
            </div>
            <p className="text-sm font-medium text-tideline-abyss">Copy the key "{fresh.name}" now. The page shows it only this one time.</p>
            <div className="mt-2 flex flex-wrap items-center gap-2">
              <code data-screenshot-hide className="tideline-mono min-w-0 flex-1 break-all rounded-sm border border-tideline-line bg-tideline-fog px-2 py-1 text-sm text-tideline-abyss">{fresh.token}</code>
              <Button type="button" size="sm" className={tidelinePrimaryButtonClass} onClick={() => void copy()}>{copied ? "Copied" : "Copy"}</Button>
              <Button type="button" size="sm" variant="secondary" className={tidelineSecondaryButtonClass} onClick={() => setFresh(null)}>Done</Button>
            </div>
            <p className="mt-2 text-xs text-tideline-slate">
              The agent sends the key in the header <code className="tideline-mono">Authorization: Bearer …</code> to <span className="tideline-mono">{freshApiBase}</span>.
            </p>
          </section>
        )}

        <div className="grid min-w-0 items-start gap-6 lg:grid-cols-[minmax(18rem,24rem)_minmax(0,1fr)]">
          <form onSubmit={create} aria-label="New API key" className={`${tidelineCardClass} p-5`}>
            <TextField label="Name of the key" value={name} maxLength={80} error={fe.errors.name}
              placeholder="For example: builder agent" onChange={(e) => { fe.clearField("name"); setName(e.target.value); }} />
            <label className="mb-4 block">
              <span className="mb-1 block text-sm font-medium text-tideline-slate">Scope</span>
              <select
                value={scope}
                onChange={(e) => {
                  fe.clearField("scope");
                  setScope(e.target.value as TrackerApiKeyScope);
                }}
                className={`${selectClass} ${fe.errors.scope ? "border-red-400" : ""}`}
              >
                {KEY_SCOPES.map((s) => (
                  <option key={s.value} value={s.value}>{s.label}</option>
                ))}
              </select>
              <FieldError msg={fe.errors.scope} />
            </label>
            <Button className={tidelinePrimaryButtonClass} disabled={busy}>{busy ? "Creating…" : "Create key"}</Button>
          </form>

          <ul aria-label="API keys" className={`divide-y divide-tideline-line ${tidelineCardClass}`}>
            {keys?.map((k) => (
              <li key={k.id} className="flex flex-wrap items-center gap-3 px-4 py-3">
                <div className="min-w-0 flex-1">
                  <div className="flex flex-wrap items-center gap-2">
                    <span className={`font-medium ${k.revokedAt ? "text-tideline-muted line-through" : "text-tideline-abyss"}`}>{k.name}</span>
                    <ScopeBadge scope={k.scope} />
                    <span className="tideline-mono tideline-tabular text-sm text-tideline-muted">ends in {k.hint}</span>
                  </div>
                  <div className="tideline-tabular mt-1 text-xs text-tideline-muted">
                    Created by {k.createdByName} on {formatMoment(k.createdAt)} · {k.lastUsedAt ? `last used ${formatMoment(k.lastUsedAt)}` : "never used"}
                    {k.revokedAt && <> · revoked by {k.revokedByName} on {formatMoment(k.revokedAt)}</>}
                  </div>
                </div>
                {!k.revokedAt && (
                  <Button type="button" size="sm" variant="secondary" className={tidelineSecondaryButtonClass} onClick={() => void revoke(k)}>
                    Revoke
                  </Button>
                )}
              </li>
            ))}
            {keys === null && <li className="px-4 py-3 text-sm text-tideline-muted">Loading…</li>}
            {keys?.length === 0 && <li className="px-4 py-3 text-sm text-tideline-muted">No keys yet.</li>}
          </ul>
        </div>
      </div>
    </PageShell>
  );
}
