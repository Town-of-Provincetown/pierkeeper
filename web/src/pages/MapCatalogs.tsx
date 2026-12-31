import { useCallback, useEffect, useState, type FormEvent } from "react";
import type { components } from "@harbor/core";
import { usePageTitle } from "../usePageTitle";
import { api } from "../auth/csrf";
import { useFlash } from "../flash/FlashProvider";
import { apiCall, serverField, serverMessage } from "../lib/apiCall";
import { formatMoment } from "../lib/format";
import { useFormErrors } from "../lib/formErrors";
import { Button } from "../ui/Button";
import { PageShell } from "../ui/PageShell";
import { TextField } from "../ui/TextField";

type Catalog = components["schemas"]["MapCatalog"];

// MapCatalogs is the console page where a super user approves the public data catalogs whose
// layers a map can offer. The admins of each organization choose the layers in Harbor settings.
export default function MapCatalogs() {
  usePageTitle("Map catalogs");
  const flash = useFlash();
  const fe = useFormErrors();
  const [catalogs, setCatalogs] = useState<Catalog[] | null>(null);
  const [failed, setFailed] = useState(false);
  const [url, setUrl] = useState("");
  const [busy, setBusy] = useState(false);
  const [removing, setRemoving] = useState<string | null>(null);

  const load = useCallback(async () => {
    setFailed(false);
    const { data, response } = await api.GET("/admin/map-catalogs");
    if (response.ok && data) setCatalogs(data);
    else setFailed(true);
  }, []);
  useEffect(() => {
    void load();
  }, [load]);

  async function approve(e: FormEvent) {
    e.preventDefault();
    fe.clearAll();
    setBusy(true);
    const { data, error, response } = await api.POST("/admin/map-catalogs", { body: { url } });
    setBusy(false);
    if (!response.ok || !data) {
      const message = serverMessage(error) ?? "We could not approve this catalog.";
      if (serverField(error) === "url") fe.setFieldError("url", message);
      else flash.error(message);
      return;
    }
    setUrl("");
    flash.success(`${data.title} is approved.`);
    void load();
  }

  async function remove(c: Catalog) {
    await apiCall(() => api.DELETE("/admin/map-catalogs/{id}", { params: { path: { id: c.id } } }), {
      flash,
      success: `${c.title} is removed.`,
    });
    setRemoving(null);
    void load();
  }

  return (
    <PageShell
      title="Map catalogs"
      subtitle="Approve the public data catalogs whose layers a Chart can offer. The admins of each organization choose the layers in Harbor settings. A layer always shows the latest data."
    >
      <form onSubmit={(e) => void approve(e)} noValidate className="tideline-surface mb-6 rounded-xl border border-tideline-line p-4">
        <TextField
          label="Address of the map layer list"
          type="url"
          inputMode="url"
          placeholder="https://…/layers.json"
          value={url}
          onChange={(e) => {
            fe.clearField("url");
            setUrl(e.target.value);
          }}
          error={fe.errors.url}
        />
        <Button type="submit" disabled={busy}>{busy ? "Reading the catalog…" : "Approve catalog"}</Button>
      </form>
      {failed && (
        <div role="alert" className="mb-4 flex items-center justify-between gap-3 rounded-lg border border-red-200 bg-red-50 px-3 py-2 text-sm text-red-700">
          <span>We could not load the catalogs.</span>
          <Button type="button" variant="secondary" size="sm" onClick={() => void load()}>Retry</Button>
        </div>
      )}
      {catalogs?.length === 0 && <p className="text-sm text-tideline-slate">No catalog is approved yet.</p>}
      {catalogs && catalogs.length > 0 && (
        <ul className="tideline-surface divide-y divide-tideline-line rounded-xl border border-tideline-line">
          {catalogs.map((c) => (
            <li key={c.id} aria-label={c.title} className="flex flex-col gap-3 p-4 sm:flex-row sm:items-start sm:justify-between">
              <div className="min-w-0 text-sm">
                <div className="font-medium text-tideline-abyss">{c.title}</div>
                <a href={c.url} target="_blank" rel="noreferrer" className="tideline-mono block wrap-break-word text-xs text-tideline-slate underline">{c.url}</a>
                <p className="mt-2 text-tideline-slate">{c.layers.join(", ")}</p>
                <p className="mt-1 text-xs text-tideline-muted">Last read {formatMoment(c.checkedAt)}</p>
                {c.checkError && (
                  <p role="alert" className="mt-1 text-xs text-red-700">The last read failed, so maps keep the last good copy. {c.checkError}</p>
                )}
              </div>
              {removing === c.id ? (
                <div className="flex shrink-0 flex-col gap-2 text-sm">
                  <span className="text-tideline-abyss">Its layers leave every Chart.</span>
                  <div className="flex gap-2">
                    <Button size="sm" onClick={() => void remove(c)}>Remove</Button>
                    <Button size="sm" variant="secondary" onClick={() => setRemoving(null)}>Keep</Button>
                  </div>
                </div>
              ) : (
                <Button size="sm" variant="secondary" className="shrink-0 self-start" onClick={() => setRemoving(c.id)}>
                  Remove<span className="sr-only"> {c.title}</span>
                </Button>
              )}
            </li>
          ))}
        </ul>
      )}
    </PageShell>
  );
}
