// Builds the diagram of the Schema page (/console/schema) from the database schema.
//
//   node web/schema-map/schemaMap.ts      (or: pnpm --filter web schema-map)
//
// It reads backend/internal/db/schema.sql, which `make schema` writes from the migrations, and
// words.json, which says what each table is and what each line says. It writes
// web/src/schema/diagram.json (the page of one Authority) and platformDiagram.json (the page of the
// whole platform, for Superusers). It stops, and names the table or the line, when the words do not
// cover the schema. So the page cannot fall behind the database without a failed check.
import { readFileSync, writeFileSync } from "node:fs";
import { resolve } from "node:path";
import ELK, { type ElkExtendedEdge, type ElkNode, type ElkPoint } from "elkjs/lib/elk.bundled.js";

type Kind = "who" | "where" | "what" | "right" | "type" | "event" | "info";
type BoxWords = {
  name: string;
  kind: Kind;
  column: number;
  row: number;
  examples: string;
  /** The numbers of the box, from the server (SchemaCounts and PlatformSchemaCounts). The page shows them in place of the examples. */
  counts?: { of: string; one: string; many: string }[];
  says: string;
  links: { to: string; label: string }[];
  /** What is different on the page of the platform. */
  platform?: { counts?: BoxWords["counts"]; links?: BoxWords["links"] };
  tables: string[];
};
type LineWords = { verb?: string; inverse?: string; main?: boolean; hide?: string; sameAs?: string };
type ExtraLine = { columns: string[]; verb: string; inverse: string; main?: boolean };
export type Words = {
  boxes: Record<string, BoxWords>;
  /** Boxes that only the page of the platform has. The other page lists the tables under notShownAs. */
  platformBoxes: Record<string, BoxWords & { notShownAs: string }>;
  platformLines: Record<string, LineWords>;
  notShown: Record<string, string[]>;
  whoDidIt: string[];
  meansPerson: string[];
  lines: Record<string, LineWords>;
  extraLines: Record<string, ExtraLine | string>;
};

type ForeignKey = { table: string; columns: string[]; target: string };
export type Schema = { tables: Map<string, Set<string>>; foreignKeys: ForeignKey[] };

export type Line = { from: string; to: string; verb: string; inverse: string; main: boolean };
type Box = Omit<BoxWords, "platform"> & { id: string };
type Model = { boxes: Box[]; lines: Line[]; notShown: { reason: string; tables: string[] }[] };

type Point = { x: number; y: number };
type Layout = {
  width: number;
  height: number;
  boxes: Record<string, { x: number; y: number; width: number; height: number }>;
  /** One entry for each line of the model, in the same order. Null: the diagram does not draw it. */
  lines: ({ points: Point[]; label: Point & { text: string } } | null)[];
};
export type Diagram = Model & { layout: Layout };

const here = import.meta.dirname;
export const SCHEMA_FILE = resolve(here, "../../backend/internal/db/schema.sql");
export const WORDS_FILE = resolve(here, "words.json");
export const DIAGRAM_FILE = resolve(here, "../src/schema/diagram.json");
export const PLATFORM_DIAGRAM_FILE = resolve(here, "../src/schema/platformDiagram.json");

/** The words of the page of the platform. */
export function platformWords(words: Words): Words {
  const boxes = Object.entries(words.boxes).map(([id, box]) => {
    // The lists of an Authority are in its own Console, so a box with no page of the platform has no link.
    return [id, { ...box, counts: box.platform?.counts ?? box.counts, links: box.platform?.links ?? [] }];
  });
  return {
    ...words,
    boxes: { ...Object.fromEntries(boxes), ...Object.fromEntries(Object.entries(words.platformBoxes).map(([id, { notShownAs: _, ...box }]) => [id, box])) },
    lines: { ...words.lines, ...words.platformLines },
    platformBoxes: {},
    platformLines: {},
  };
}

export function parseSchema(sql: string): Schema {
  const tables = new Map<string, Set<string>>();
  const foreignKeys: ForeignKey[] = [];
  for (const row of sql.split("\n")) {
    const column = /^table (\S+) column (\S+) /.exec(row);
    if (column) {
      if (!tables.has(column[1])) tables.set(column[1], new Set());
      tables.get(column[1])!.add(column[2]);
      continue;
    }
    const key = /^table (\S+) constraint \S+ FOREIGN KEY \(([^)]*)\) REFERENCES (\w+)\(/.exec(row);
    if (key) foreignKeys.push({ table: key[1], columns: key[2].split(", "), target: key[3] });
  }
  return { tables, foreignKeys };
}

/** Puts the tables in their boxes and turns the foreign keys into lines. Throws the full list of
 *  what the words do not cover. */
export function buildModel(schema: Schema, words: Words): Model {
  const problems: string[] = [];
  const boxOf = new Map<string, string>();
  const seen = new Set<string>();
  const place = (table: string) => {
    if (seen.has(table)) problems.push(`Table "${table}" is in words.json two times.`);
    if (!schema.tables.has(table)) problems.push(`Table "${table}" is in words.json, but not in the database.`);
    seen.add(table);
  };
  for (const [id, box] of Object.entries(words.boxes))
    for (const table of box.tables) {
      place(table);
      boxOf.set(table, id);
    }
  const notShown = [
    ...Object.values(words.platformBoxes).map(({ notShownAs, tables }) => ({ reason: notShownAs, tables })),
    ...Object.entries(words.notShown).map(([reason, tables]) => ({ reason, tables })),
  ];
  for (const { tables } of notShown) tables.forEach(place);
  for (const table of schema.tables.keys())
    if (!seen.has(table))
      problems.push(`Table "${table}" has no words. Add it to a box, or to "notShown", in web/schema-map/words.json.`);

  const whoDidIt = words.whoDidIt.map((pattern) => new RegExp(pattern));
  // Each pair of boxes that the database links, with one column as the example for a message.
  const pairs = new Map<string, string>();
  for (const key of schema.foreignKeys) {
    const from = boxOf.get(key.table);
    let to = boxOf.get(key.target);
    if (!from || !to) continue;
    // A composite key carries tenant_id with the column that has the meaning.
    const column = key.columns.find((name) => name !== "tenant_id") ?? "tenant_id";
    if (whoDidIt.some((pattern) => pattern.test(column))) continue;
    if (words.meansPerson.includes(key.target)) to = "person";
    // A table of a box that points to another table of the same box is a detail of the box. A
    // table that points to itself is a line: a place in a place.
    if (from === to && key.table !== key.target && !words.lines[`${from}>${to}`]) continue;
    if (!pairs.has(`${from}>${to}`)) pairs.set(`${from}>${to}`, `${key.table}.${column}`);
  }

  const lines: Line[] = [];
  const add = (pair: string, line: { verb: string; inverse: string; main?: boolean }) => {
    const [from, to] = pair.split(">");
    lines.push({ from, to, verb: line.verb, inverse: line.inverse, main: line.main ?? false });
  };
  for (const [pair, column] of pairs) {
    const line = words.lines[pair];
    if (!line) problems.push(`The line "${pair}" (${column}) has no words. Add it to "lines" in web/schema-map/words.json.`);
    else if (line.sameAs && !pairs.has(line.sameAs)) problems.push(`The line "${pair}" is the same as "${line.sameAs}", which the database does not have.`);
  }
  for (const [pair, line] of Object.entries(words.lines)) {
    if (!pairs.has(pair)) problems.push(`The line "${pair}" is in words.json, but the database does not link those boxes.`);
    else if (line.verb && line.inverse) add(pair, { verb: line.verb, inverse: line.inverse, main: line.main });
    else if (!line.hide && !line.sameAs) problems.push(`The line "${pair}" needs a verb and an inverse, or a reason to hide it.`);
  }
  for (const [pair, line] of Object.entries(words.extraLines)) {
    if (typeof line === "string") continue;
    for (const name of line.columns) {
      const [table, column] = name.split(".");
      if (!schema.tables.get(table)?.has(column)) problems.push(`The extra line "${pair}" names ${name}, which is not in the database.`);
    }
    add(pair, line);
  }
  if (problems.length > 0) throw new Error(`The Schema page does not match the database:\n- ${problems.join("\n- ")}`);
  return {
    boxes: Object.entries(words.boxes).map(([id, { platform: _, ...box }]) => ({ id, ...box })),
    lines,
    notShown,
  };
}

const BOX = { width: 168, height: 88 };
const SIDE = 66;
// A width for a label without a browser: wide enough for Geist at 17 px.
const labelWidth = (text: string) => Math.ceil(text.length * 8.4) + 12;
const round = (value: number) => Math.round(value * 10) / 10;

export async function layOut(model: Model): Promise<Layout> {
  const column = new Map(model.boxes.map((box) => [box.id, box.column]));
  const firstColumn = model.boxes.filter((box) => box.column === 0).sort((a, b) => a.row - b.row).map((box) => box.id);
  const isSide = (line: Line) => firstColumn.includes(line.from) && firstColumn.includes(line.to);
  // The words of a line read from left to right, so they start at the box on the left.
  const drawn = model.lines
    .map((line, index) => {
      const forward = column.get(line.from)! < column.get(line.to)!;
      return { line, index, left: forward ? line.from : line.to, right: forward ? line.to : line.from, text: forward ? line.verb : line.inverse };
    })
    .filter(({ line }) => line.main);
  const across = drawn.filter(({ line }) => !isSide(line));

  let best: { graph: ElkNode; score: number } | undefined;
  for (const placement of ["NETWORK_SIMPLEX", "BRANDES_KOEPF"])
    for (const seed of [1, 2, 3, 4]) {
      const ports = new Map<string, string[]>(model.boxes.map((box) => [box.id, []]));
      const edges: ElkExtendedEdge[] = across.map(({ index, left, right, text }) => {
        ports.get(left)!.push(`${index}s`);
        ports.get(right)!.push(`${index}t`);
        return {
          id: String(index),
          sources: [`${index}s`],
          targets: [`${index}t`],
          labels: [{ text, width: labelWidth(text), height: 20, layoutOptions: { "elk.edgeLabels.inline": "true" } }],
        };
      });
      const graph: ElkNode = await new ELK().layout({
        id: "root",
        layoutOptions: {
          "elk.algorithm": "layered",
          "elk.direction": "RIGHT",
          "elk.edgeRouting": "ORTHOGONAL",
          "elk.edgeLabels.inline": "true",
          // Each box stays in its column: the layers come from the positions below.
          "elk.layered.layering.strategy": "INTERACTIVE",
          "elk.randomSeed": String(seed),
          "elk.layered.crossingMinimization.semiInteractive": "true",
          "elk.layered.nodePlacement.strategy": placement,
          "elk.layered.thoroughness": "40",
          "elk.layered.spacing.nodeNodeBetweenLayers": "20",
          "elk.layered.spacing.edgeNodeBetweenLayers": "10",
          "elk.layered.spacing.edgeEdgeBetweenLayers": "10",
          "elk.spacing.nodeNode": "28",
          "elk.spacing.edgeNode": "18",
          "elk.spacing.edgeEdge": "13",
          "elk.spacing.edgeLabel": "3",
        },
        children: model.boxes.map((box) => ({
          id: box.id,
          ...BOX,
          layoutOptions: {
            "elk.portConstraints": "FREE",
            "elk.nodeSize.constraints": "PORTS MINIMUM_SIZE",
            "elk.nodeSize.minimum": `(${BOX.width},${BOX.height})`,
            "elk.spacing.portPort": "15",
            "elk.spacing.portsSurrounding": "[top=12,left=12,bottom=12,right=12]",
            "elk.position": `(${box.column * 600},${box.row * 400})`,
            "elk.alignment": box.column === 0 ? "LEFT" : "CENTER",
          },
          ports: ports.get(box.id)!.map((id) => ({ id, width: 0.01, height: 0.01 })),
        })),
        edges,
      });
      const order = firstColumn.map((id) => graph.children!.find((child) => child.id === id)!.y!);
      if (order.some((y, i) => i > 0 && y < order[i - 1])) continue;
      const score = crossings(graph) * 14 + graph.width! * 0.6 + graph.height! * 0.5;
      if (!best || score < best.score) best = { graph, score };
    }
  if (!best) throw new Error("No layout keeps the first column in order.");

  const { graph } = best;
  const shift = (point: ElkPoint): Point => ({ x: round(point.x + SIDE), y: round(point.y) });
  const boxes: Layout["boxes"] = {};
  for (const child of graph.children!)
    boxes[child.id] = { ...shift({ x: child.x!, y: child.y! }), width: round(child.width!), height: round(child.height!) };

  const lines: Layout["lines"] = model.lines.map(() => null);
  for (const edge of graph.edges!) {
    const section = edge.sections![0];
    const label = edge.labels![0];
    lines[Number(edge.id)] = {
      points: [section.startPoint, ...(section.bendPoints ?? []), section.endPoint].map(shift),
      label: { ...shift({ x: label.x! + label.width! / 2, y: label.y! + label.height! / 2 }), text: label.text! },
    };
  }
  // The lines between two boxes of the first column run down the left side.
  drawn
    .filter(({ line }) => isSide(line))
    .forEach(({ line, index, text }, lane) => {
      const start = boxes[line.to];
      const end = boxes[line.from];
      const x = start.x - 34 - lane * 58;
      const y1 = round(start.y + start.height / 2);
      const y2 = round(end.y + (end.height * (lane + 1)) / 4);
      lines[index] = {
        points: [{ x: start.x, y: y1 }, { x, y: y1 }, { x, y: y2 }, { x: end.x, y: y2 }],
        label: { x, y: round((y1 + y2) / 2), text },
      };
    });
  return { width: round(graph.width! + SIDE), height: round(graph.height!), boxes, lines };
}

function crossings(graph: ElkNode): number {
  const parts = graph.edges!.flatMap((edge) => {
    const section = edge.sections![0];
    const points = [section.startPoint, ...(section.bendPoints ?? []), section.endPoint];
    return points.slice(1).map((end, i) => ({ id: edge.id, start: points[i], end }));
  });
  const flat = parts.filter((part) => Math.abs(part.start.y - part.end.y) < 0.5);
  const upright = parts.filter((part) => Math.abs(part.start.x - part.end.x) < 0.5);
  const between = (value: number, a: number, b: number) => value > Math.min(a, b) + 1 && value < Math.max(a, b) - 1;
  let count = 0;
  for (const h of flat)
    for (const v of upright)
      if (h.id !== v.id && between(v.start.x, h.start.x, h.end.x) && between(h.start.y, v.start.y, v.end.y)) count++;
  return count;
}

export const readSchema = () => parseSchema(readFileSync(SCHEMA_FILE, "utf8"));
export const readWords = () => JSON.parse(readFileSync(WORDS_FILE, "utf8")) as Words;

if (process.argv[1] && resolve(process.argv[1]) === import.meta.filename) {
  try {
    const words = readWords();
    for (const [file, from] of [[DIAGRAM_FILE, words], [PLATFORM_DIAGRAM_FILE, platformWords(words)]] as const) {
      const model = buildModel(readSchema(), from);
      writeFileSync(file, `${JSON.stringify({ ...model, layout: await layOut(model) }, null, 1)}\n`);
      console.log(`wrote ${file}: ${model.boxes.length} boxes, ${model.lines.length} lines`);
    }
  } catch (error) {
    console.error(error instanceof Error ? error.message : error);
    process.exitCode = 1;
  }
}
