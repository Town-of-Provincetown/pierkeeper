// The data of the Schema page. web/schema-map/schemaMap.ts writes diagram.json from the database
// schema and the words. Do not edit diagram.json.
import type { components } from "@harbor/core";
import data from "./diagram.json";

export type SchemaCounts = components["schemas"]["SchemaCounts"];

export type SchemaBox = {
  id: string;
  name: string;
  examples: string;
  counts?: { of: keyof SchemaCounts; one: string; many: string }[];
  says: string;
  links: { to: string; label: string }[];
  tables: string[];
};
export type SchemaLine = { from: string; to: string; verb: string; inverse: string };
type Point = { x: number; y: number };
type SchemaDiagram = {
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

export const diagram: SchemaDiagram = data as SchemaDiagram;
export const boxById = new Map(diagram.boxes.map((box) => [box.id, box]));

/** What a box says about the other boxes: "is owned by" a Person. */
export function connectionsOf(id: string): { words: string; other: SchemaBox }[] {
  return diagram.lines.flatMap((line) => {
    if (line.from === id) return [{ words: line.verb, other: boxById.get(line.to)! }];
    if (line.to === id) return [{ words: line.inverse, other: boxById.get(line.from)! }];
    return [];
  });
}

/** What the authority in the address has: the numbers of its records, and its name. */
export type Scope = { counts?: SchemaCounts; authority?: string };

/** The small text of a box: what this authority has. It is the examples until the numbers load. */
export function boxRows(box: SchemaBox, { counts, authority }: Scope): string[] {
  if (box.id === "authority" && authority) return wrap(authority.split(" "));
  if (!counts || !box.counts) return wrap(box.examples.split(/(?<=,) /));
  return box.counts.map(({ of, one, many }) => `${counts[of].toLocaleString("en-US")} ${counts[of] === 1 ? one : many}`);
}

/** Joins the parts in rows that fit the width of a box. */
function wrap(parts: string[]): string[] {
  const rows: string[] = [];
  for (const part of parts) {
    const last = rows.at(-1);
    if (last && `${last} ${part}`.length <= 19) rows[rows.length - 1] = `${last} ${part}`;
    else rows.push(part);
  }
  return rows;
}

export const withArticle = (name: string) => `${/^[AEIOU]/.test(name) ? "an" : "a"} ${name}`;
