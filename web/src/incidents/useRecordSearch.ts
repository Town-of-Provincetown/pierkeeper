import { useEffect, useState } from "react";
import { api } from "../auth/csrf";
import { serverMessage } from "../lib/apiCall";
import { useTenant } from "../tenant/TenantThemeProvider";
import type { LogEntrySubjectKind } from "./types";

/** `label` tells the record from others with the same name. `detail` helps a person to choose. */
export type RecordHit = { kind: LogEntrySubjectKind; id: string; label: string; detail: string };

export const UNNAMED_VESSEL = "Unnamed vessel";
const SEARCH_DELAY_MS = 250;

/** Searches the moorings, vessels and people of this town while a person types. */
export function useRecordSearch(q: string): { hits: RecordHit[] | null; problem: string } {
  const slug = useTenant()?.slug;
  const [hits, setHits] = useState<RecordHit[] | null>(null);
  const [problem, setProblem] = useState("");
  const text = q.trim();

  useEffect(() => {
    setHits(null);
    setProblem("");
    if (!text) return;
    let active = true;
    const timer = setTimeout(async () => {
      const { data, error } = await api.GET("/search", { params: { query: { q: text } } });
      if (!active) return;
      if (!data) {
        setProblem(serverMessage(error) ?? "The search did not work. Try again.");
        return;
      }
      // An admin of more than one town gets records of each. An entry names records of this town.
      const here = (item: { tenantSlug?: string | null }) => !slug || !item.tenantSlug || item.tenantSlug === slug;
      setHits([
        ...data.moorings.filter(here).map((m) => ({ kind: "mooring" as const, id: m.id, label: m.label, detail: m.holderName ?? "" })),
        ...data.vessels.filter(here).map((v) => ({
          kind: "vessel" as const, id: v.id, label: v.label || UNNAMED_VESSEL,
          detail: [v.number, v.ownerName].filter((d) => d && !v.label.includes(d)).join(" · "),
        })),
        ...data.people.filter(here).flatMap((p) =>
          p.userId ? [{ kind: "person" as const, id: p.userId, label: p.label, detail: [p.email, p.phone].filter((d) => d && !p.label.includes(d)).join(" · ") }] : []),
      ]);
    }, SEARCH_DELAY_MS);
    return () => { active = false; clearTimeout(timer); };
  }, [text, slug]);

  return { hits, problem };
}
