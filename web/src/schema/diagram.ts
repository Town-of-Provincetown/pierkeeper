// The data of the Schema page. web/schema-map/schemaMap.ts writes diagram.json from the database
// schema and the words. Do not edit diagram.json.
import data from "./diagram.json";

export type SchemaBox = {
  id: string;
  name: string;
  examples: string;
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

export const diagram: SchemaDiagram = data;
export const boxById = new Map(diagram.boxes.map((box) => [box.id, box]));

/** What a box says about the other boxes: "is owned by" a Person. */
export function connectionsOf(id: string): { words: string; other: SchemaBox }[] {
  return diagram.lines.flatMap((line) => {
    if (line.from === id) return [{ words: line.verb, other: boxById.get(line.to)! }];
    if (line.to === id) return [{ words: line.inverse, other: boxById.get(line.from)! }];
    return [];
  });
}

export const withArticle = (name: string) => `${/^[AEIOU]/.test(name) ? "an" : "a"} ${name}`;
