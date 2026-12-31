import { useCallback, useEffect, useRef, useState } from "react";
import type { components } from "@harbor/core";
import { api } from "../auth/csrf";
import { useAutosave } from "../lib/useAutosave";
import { Button } from "../ui/Button";
import { SaveStatus } from "../ui/SaveStatus";
import { refetchMapData } from "./useMapData";

type Choice = components["schemas"]["CatalogLayerChoice"];

// CatalogLayerPicker is the "Catalog layers" section of Harbor settings. An admin chooses the
// layers of the approved data catalogs that the Chart offers in Map Layers. A chosen layer
// always shows the latest data, so there is nothing to review later.
export function CatalogLayerPicker() {
  const [choices, setChoices] = useState<Choice[] | null>(null);
  const [failed, setFailed] = useState(false);

  const load = useCallback(async () => {
    setFailed(false);
    const { data, response } = await api.GET("/admin/catalog-layers");
    if (response.ok && Array.isArray(data)) setChoices(data);
    else setFailed(true);
  }, []);
  useEffect(() => {
    void load();
  }, [load]);

  // A layer that does not reach this harbor is no choice, unless it is chosen already.
  const shown = (choices ?? []).filter((c) => c.coversHarbor || c.selected);
  const catalogs = [...new Map(shown.map((c) => [c.layer.catalogId, c.layer.catalogTitle]))];

  return (
    <section aria-label="Catalog layers" className="border-t pt-3 space-y-2 min-w-0">
      <div className="font-medium text-slate-700">Catalog layers</div>
      {failed && (
        <div role="alert" className="flex items-center justify-between gap-2 text-xs text-red-700">
          <span>We could not load the catalog layers.</span>
          <Button size="sm" variant="secondary" onClick={() => void load()}>Retry</Button>
        </div>
      )}
      {!failed && choices && shown.length === 0 && (
        <p className="text-xs text-slate-500">No approved catalog has layers for this harbor. A super user approves catalogs.</p>
      )}
      {shown.length > 0 && (
        <p className="text-xs text-slate-500">
          Choose the layers that people can turn on in Map Layers. Each layer always shows the latest data. When you place a mooring, the map says what these layers have at the pin.
        </p>
      )}
      {catalogs.map(([id, title]) => (
        <fieldset key={id} className="min-w-0">
          <legend className="text-xs font-medium text-slate-600">{title}</legend>
          {shown.filter((c) => c.layer.catalogId === id).map((c) => (
            <ChoiceRow key={c.layer.id} choice={c} />
          ))}
        </fieldset>
      ))}
    </section>
  );
}

function ChoiceRow({ choice }: { choice: Choice }) {
  const { layer } = choice;
  const [selected, setSelected] = useState(choice.selected);
  const wanted = useRef(selected);
  const autosave = useAutosave({
    save: async () => {
      const { error, response } = await api.PUT("/admin/catalog-layers/{catalogId}/{layerId}", {
        params: { path: { catalogId: layer.catalogId, layerId: layer.id } },
        body: { selected: wanted.current },
      });
      if (!response.ok) return { ok: false, error: (error as { message?: string } | undefined)?.message };
      void refetchMapData();
      return { ok: true };
    },
  });
  return (
    <div className="flex flex-wrap items-start justify-between gap-x-2">
      <label className="flex min-h-11 md:min-h-0 min-w-0 flex-1 cursor-pointer items-start gap-2 py-1 text-xs text-slate-700">
        <input
          type="checkbox"
          className="mt-0.5 h-4 w-4 shrink-0"
          checked={selected}
          onChange={(e) => {
            wanted.current = e.target.checked;
            setSelected(e.target.checked);
            void autosave.saveNow();
          }}
        />
        <span className="min-w-0">
          <span className="block font-medium">{layer.title}</span>
          {layer.description && <span className="block text-slate-500">{layer.description}</span>}
        </span>
      </label>
      <SaveStatus status={autosave.status} error={autosave.error} onRetry={() => void autosave.retry()} />
    </div>
  );
}
