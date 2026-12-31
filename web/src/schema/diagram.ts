// The data of the two Schema pages. web/schema-map/schemaMap.ts writes diagram.json (one Authority)
// and platformDiagram.json (the whole platform) from the database schema and the words. Do not edit
// the two files.
import type { components } from "@harbor/core";
import data from "./diagram.json";
import platformData from "./platformDiagram.json";

export type SchemaCounts = components["schemas"]["SchemaCounts"];
export type PlatformSchemaCounts = components["schemas"]["PlatformSchemaCounts"];

export type SchemaBox = {
  id: string;
  name: string;
  examples: string;
  counts?: { of: keyof PlatformSchemaCounts; one: string; many: string }[];
  says: string;
  links: { to: string; label: string }[];
  tables: string[];
};
export type SchemaLine = { from: string; to: string; verb: string; inverse: string };
type Point = { x: number; y: number };
export type Diagram = {
  boxes: SchemaBox[];
  lines: SchemaLine[];
  notShown: { reason: string; tables: string[] }[];
  layout: {
    width: number;
    height: number;
    boxes: Record<string, Point & { width: number; height: number }>;
    lines: ({ points: Point[]; label: Point & { text: string } } | null)[];
  };
};

export const diagram = data as Diagram;
export const platformDiagram = platformData as Diagram;

const boxOf = ({ boxes }: Diagram, id: string) => boxes.find((box) => box.id === id)!;

/** What a box says about the other boxes: "is owned by" a Person. */
export function connectionsOf(diagram: Diagram, id: string): { words: string; other: SchemaBox }[] {
  return diagram.lines.flatMap((line) => {
    if (line.from === id) return [{ words: line.verb, other: boxOf(diagram, line.to) }];
    if (line.to === id) return [{ words: line.inverse, other: boxOf(diagram, line.from) }];
    return [];
  });
}

/** What the page counts: the numbers of the records, and the name of the authority in the address. */
export type Scope = { counts?: Partial<PlatformSchemaCounts>; authority?: string };

/** The small text of a box: how many records there are now. It is the examples until the numbers load. */
export function boxRows(box: SchemaBox, { counts, authority }: Scope): string[] {
  if (box.id === "authority" && authority) return wrap(authority.split(" "));
  if (!counts || !box.counts) return wrap(box.examples.split(/(?<=,) /));
  return box.counts.map(({ of, one, many }) => {
    const count = counts[of] ?? 0;
    return `${count.toLocaleString("en-US")} ${count === 1 ? one : many}`;
  });
}

/** Joins the parts in rows that fit the width of a box. */
function wrap(parts: string[]): string[] {
  const rows: string[] = [];
  for (const part of parts) {
    const last = rows.at(-1);
    if (last && `${last} ${part}`.length <= 18) rows[rows.length - 1] = `${last} ${part}`;
    else rows.push(part);
  }
  return rows;
}

export const withArticle = (name: string) => `${/^[AEIOU]/.test(name) ? "an" : "a"} ${name}`;
