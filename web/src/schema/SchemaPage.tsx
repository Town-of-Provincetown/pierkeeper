import { useCallback, useEffect, useState } from "react";
import { Link, useSearchParams } from "react-router";
import { api } from "../auth/csrf";
import { useTenant } from "../tenant/TenantThemeProvider";
import { Button } from "../ui/Button";
import { usePageTitle } from "../usePageTitle";
import { Card } from "../ui/Card";
import { PageShell } from "../ui/PageShell";
import { boxRows, connectionsOf, diagram as authorityDiagram, platformDiagram, withArticle, type Diagram, type SchemaBox, type Scope } from "./diagram";
import { SchemaDiagram } from "./SchemaDiagram";

/** What one part is, how it connects, where to open it, and the tables that hold it. */
function PartDetails({ diagram, box, onSelect }: { diagram: Diagram; box: SchemaBox; onSelect: (id: string) => void }) {
  return (
    <div className="grid gap-5 @4xl:grid-cols-2">
      <div className="space-y-4">
        <p className="text-[15px] leading-relaxed text-tideline-abyss">{box.says}</p>
        {box.links.length === 0 && (
          <p className="text-sm text-tideline-slate">Each Authority has these records in its own Console.</p>
        )}
        <div className="flex flex-wrap gap-2">
          {box.links.map((link) => (
            <Link
              key={link.to}
              to={link.to}
              className="inline-flex min-h-11 items-center rounded-lg border border-tideline-line bg-tideline-paper px-3.5 py-2 text-sm font-medium text-tideline-abyss transition-colors hover:bg-tideline-fog focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta motion-reduce:transition-none"
            >
              Open {link.label}
            </Link>
          ))}
        </div>
        <details className="text-sm text-tideline-slate">
          <summary className="min-h-11 cursor-pointer py-3 font-medium">Database tables ({box.tables.length})</summary>
          <p className="tideline-mono break-words text-[13px]">{box.tables.join(", ")}</p>
        </details>
      </div>
      <div>
        <h3 className="mb-1 text-sm font-semibold text-tideline-abyss">How it connects</h3>
        <ul aria-label={`Connections of ${box.name}`} className="divide-y divide-tideline-line">
          {connectionsOf(diagram, box.id).map(({ words, other }) => (
            <li key={`${words} ${other.id}`} className="text-sm text-tideline-slate">
              <button
                type="button"
                onClick={() => onSelect(other.id)}
                className="min-h-11 w-full py-2 text-left hover:text-tideline-abyss focus-visible:outline-2 focus-visible:outline-tideline-magenta"
              >
                {box.name} {words}{" "}
                <span className="font-medium text-tideline-abyss underline decoration-tideline-line underline-offset-4">
                  {withArticle(other.name)}
                </span>
              </button>
            </li>
          ))}
        </ul>
      </div>
    </div>
  );
}

// SchemaPage is the "Schema" page of the Engine Room. It shows how the parts of PierKeeper work
// together. A script builds the diagram from the database schema (web/schema-map/schemaMap.ts).
// The numbers are the records of the authority in the address. Without them the page still works.
// With `platform`, it is the "Schema" page of the Platform group, for Superusers: the numbers of all
// authorities together, and also the parts that only Superusers have.
export default function SchemaPage({ platform = false }: { platform?: boolean }) {
  const title = platform ? "Platform schema" : "Schema";
  usePageTitle(title);
  const diagram = platform ? platformDiagram : authorityDiagram;
  const [params, setParams] = useSearchParams();
  const selected = diagram.boxes.find((box) => box.id === params.get("part"));
  const select = (id: string) =>
    setParams(id === selected?.id ? {} : { part: id }, { replace: true, preventScrollReset: true });

  const tenant = useTenant();
  const authority = platform ? undefined : tenant?.name;
  const [counts, setCounts] = useState<Scope["counts"]>();
  const [countsFailed, setCountsFailed] = useState(false);
  const loadCounts = useCallback(async () => {
    setCountsFailed(false);
    try {
      const { data } = platform ? await api.GET("/admin/platform/schema/counts") : await api.GET("/admin/schema/counts");
      if (data) setCounts(data);
      else setCountsFailed(true);
    } catch {
      setCountsFailed(true);
    }
  }, [platform]);
  useEffect(() => {
    void loadCounts();
  }, [loadCounts]);
  const scope: Scope = { counts, authority };

  // On a phone, a connection can open a part that is off the screen.
  const selectedId = selected?.id;
  useEffect(() => {
    if (selectedId) document.getElementById(`part-${selectedId}`)?.scrollIntoView?.({ block: "nearest" });
  }, [selectedId]);

  return (
    <PageShell
      title={title}
      subtitle={`How the parts of PierKeeper work together${platform ? ", with the records of all Authorities" : authority ? `, with what ${authority} has now` : ""}. Select a part to see what it is and where to find it.`}
      maxWidth="max-w-[1720px]"
    >
      <div className="@container space-y-4">
        {countsFailed && (
          <div role="alert" className="flex items-center justify-between gap-3 rounded-lg border border-red-200 bg-red-50 px-3 py-2 text-sm text-red-700">
            <span>We could not count the records. The parts show examples.</span>
            <Button type="button" variant="secondary" size="sm" onClick={() => void loadCounts()}>
              Retry
            </Button>
          </div>
        )}
        {/* Wide: the diagram, with the selected part below it. */}
        <div className="hidden space-y-4 @4xl:block">
          <Card className="overflow-x-auto p-4">
            <SchemaDiagram diagram={diagram} selected={selected?.id} onSelect={select} scope={scope} />
          </Card>
          {selected && (
            <Card className="p-5">
              <section aria-label={selected.name}>
                <h2 className="mb-2 text-lg font-semibold text-tideline-abyss">{selected.name}</h2>
                <PartDetails diagram={diagram} box={selected} onSelect={select} />
              </section>
            </Card>
          )}
        </div>

        {/* Narrow: the same parts as a list. A diagram this wide is hard to read on a phone. */}
        <ul aria-label="Parts of PierKeeper" className="space-y-2 @4xl:hidden">
          {diagram.boxes.map((box) => (
            <li key={box.id} id={`part-${box.id}`} className="scroll-mt-4">
              <Card>
                <button
                  type="button"
                  aria-expanded={box.id === selected?.id}
                  onClick={() => select(box.id)}
                  className="flex min-h-11 w-full items-center justify-between gap-3 px-4 py-3 text-left focus-visible:outline-2 focus-visible:outline-tideline-magenta"
                >
                  <span>
                    <span className="block text-base font-semibold text-tideline-abyss">{box.name}</span>{" "}
                    <span className="block text-sm text-tideline-slate">{boxRows(box, scope).join(counts && box.counts ? ", " : " ")}</span>
                  </span>
                  <span aria-hidden="true" className="text-lg text-tideline-slate">{box.id === selected?.id ? "−" : "+"}</span>
                </button>
                {box.id === selected?.id && (
                  <div className="border-t border-tideline-line px-4 py-4">
                    <PartDetails diagram={diagram} box={box} onSelect={select} />
                  </div>
                )}
              </Card>
            </li>
          ))}
        </ul>

        <details className="text-sm text-tideline-slate">
          <summary className="min-h-11 cursor-pointer py-3 font-medium">What this page does not show</summary>
          <ul className="list-disc space-y-1 pl-5">
            {diagram.notShown.map(({ reason, tables }) => (
              <li key={reason}>
                {reason} ({tables.length} {tables.length === 1 ? "table" : "tables"})
              </li>
            ))}
          </ul>
        </details>
      </div>
    </PageShell>
  );
}
