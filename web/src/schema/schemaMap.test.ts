import { describe, expect, it } from "vitest";
import { ADMIN_GROUPS } from "../nav/navLinks";
import { buildModel, layOut, parseSchema, readSchema, readWords, type Words } from "../../schema-map/schemaMap";
import { diagram } from "./diagram";

// A small database: a boat has an owner and a berth, and a clerk recorded it.
const SQL = [
  "table people column id uuid not null",
  "table berths column id uuid not null",
  "table berths column parent_id uuid",
  "table berths constraint berths_parent_fkey FOREIGN KEY (tenant_id, parent_id) REFERENCES berths(tenant_id, id)",
  "table boats column id uuid not null",
  "table boats column owner_id uuid",
  "table boats column note_subject_id uuid",
  "table boats constraint boats_owner_fkey FOREIGN KEY (owner_id) REFERENCES people(id)",
  "table boats constraint boats_recorded_fkey FOREIGN KEY (recorded_by_user_id) REFERENCES people(id)",
  "table boats constraint boats_berth_fkey FOREIGN KEY (tenant_id, berth_id) REFERENCES berths(tenant_id, id) ON DELETE CASCADE",
].join("\n");
const box = (name: string, column: number, row: number, tables: string[]) => ({ name, column, row, tables, kind: "what" as const, examples: "", says: "", links: [] });
const words = (): Words => ({
  boxes: { person: box("Person", 0, 0, ["people"]), thing: box("Thing", 0, 1, ["boats"]), place: box("Place", 1, 0, ["berths"]) },
  notShown: {},
  whoDidIt: ["_by_user_id$"],
  meansPerson: [],
  lines: {
    "thing>person": { verb: "is owned by", inverse: "owns", main: true },
    "thing>place": { verb: "is at", inverse: "holds", main: true },
    "place>place": { verb: "is part of", inverse: "contains" },
  },
  extraLines: {},
});

describe("the script that draws the Schema page", () => {
  it("covers every table and every line of the database, and diagram.json is current", async () => {
    // A failure here names what to add to web/schema-map/words.json. Then run
    // `pnpm --filter web schema-map` and commit web/src/schema/diagram.json.
    const model = buildModel(readSchema(), readWords());
    expect(diagram, "Run `pnpm --filter web schema-map` and commit the file.").toEqual({ ...model, layout: await layOut(model) });
  });

  it("links only to pages that are in the Admin menu", () => {
    const menu = ADMIN_GROUPS.flatMap((group) => group.links);
    for (const link of diagram.boxes.flatMap((part) => part.links))
      expect(menu).toContainEqual(expect.objectContaining({ to: link.to, label: link.label }));
  });

  it("turns foreign keys into lines and leaves out who recorded a row", () => {
    const withoutOwner = words();
    delete withoutOwner.lines["thing>person"];
    const sql = SQL.split("\n").filter((row) => !row.includes("boats_owner_fkey")).join("\n");
    expect(buildModel(parseSchema(sql), withoutOwner).lines).toEqual([
      { from: "thing", to: "place", verb: "is at", inverse: "holds", main: true },
      { from: "place", to: "place", verb: "is part of", inverse: "contains", main: false },
    ]);
  });

  it("names a new table, a new line and stale words", () => {
    const schema = parseSchema(`${SQL}\ntable trucks column id uuid not null`);
    const stale = words();
    delete stale.lines["thing>place"];
    stale.lines["person>place"] = { verb: "sits in", inverse: "seats" };
    stale.notShown.Old = ["wagons", "boats"];
    stale.extraLines["thing>person"] = { columns: ["boats.color"], verb: "x", inverse: "y" };
    expect(() => buildModel(schema, stale)).toThrow(/Table "trucks" has no words/);
    expect(() => buildModel(schema, stale)).toThrow(/The line "thing>place" \(boats.berth_id\) has no words/);
    expect(() => buildModel(schema, stale)).toThrow(/"person>place" is in words.json, but the database does not link/);
    expect(() => buildModel(schema, stale)).toThrow(/Table "wagons" is in words.json, but not in the database/);
    expect(() => buildModel(schema, stale)).toThrow(/Table "boats" is in words.json two times/);
    expect(() => buildModel(schema, stale)).toThrow(/names boats.color, which is not in the database/);
  });

  it("asks for a verb, or a reason to hide a line", () => {
    const empty = words();
    empty.lines["place>place"] = {};
    empty.lines["thing>place"] = { sameAs: "place>thing" };
    expect(() => buildModel(parseSchema(SQL), empty)).toThrow(/"place>place" needs a verb and an inverse/);
    expect(() => buildModel(parseSchema(SQL), empty)).toThrow(/the same as "place>thing", which the database does not have/);
  });
});
