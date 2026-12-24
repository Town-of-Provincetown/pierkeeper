import { describe, expect, it } from "vitest";
import { ADMIN_GROUPS, COMPLIANCE_GROUP, PLATFORM_GROUP, TRACKER_GROUP } from "../nav/navLinks";
import { buildModel, layOut, parseSchema, platformWords, readSchema, readWords, type Words } from "../../schema-map/schemaMap";
import { diagram, platformDiagram } from "./diagram";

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
  platformBoxes: {},
  platformLines: {},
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
  it("covers every table and every line of the database, and the two diagrams are current", async () => {
    // A failure here names what to add to web/schema-map/words.json. Then run
    // `pnpm --filter web schema-map` and commit web/src/schema/*.json.
    for (const [drawn, from] of [[diagram, readWords()], [platformDiagram, platformWords(readWords())]] as const) {
      const model = buildModel(readSchema(), from);
      expect(drawn, "Run `pnpm --filter web schema-map` and commit the files.").toEqual({ ...model, layout: await layOut(model) });
    }
  });

  it("links only to pages that are in the Admin menu", () => {
    const menu = ADMIN_GROUPS.flatMap((group) => group.links);
    for (const link of diagram.boxes.flatMap((part) => part.links))
      expect(menu).toContainEqual(expect.objectContaining({ to: link.to, label: link.label }));
    const platformMenu = [PLATFORM_GROUP, COMPLIANCE_GROUP, TRACKER_GROUP].flatMap((group) => group.links);
    for (const link of platformDiagram.boxes.flatMap((part) => part.links))
      expect(platformMenu).toContainEqual(expect.objectContaining({ to: link.to, label: link.label }));
  });

  it("adds the parts of the platform to the page of the platform only", () => {
    const own = words();
    const { place, ...boxes } = own.boxes;
    const split: Words = {
      ...own,
      boxes: { ...boxes, person: { ...own.boxes.person, links: [{ to: "/a", label: "A" }], platform: { links: [{ to: "/b", label: "B" }] } } },
      platformBoxes: { place: { ...place, notShownAs: "Berths" } },
      lines: { "thing>person": own.lines["thing>person"] },
      platformLines: { "thing>place": own.lines["thing>place"], "place>place": own.lines["place>place"] },
    };
    const town = buildModel(parseSchema(SQL), split);
    expect(town.boxes.map((part) => part.id)).toEqual(["person", "thing"]);
    expect(town.notShown).toEqual([{ reason: "Berths", tables: ["berths"] }]);
    expect(town.boxes[0].links).toEqual([{ to: "/a", label: "A" }]);
    const whole = buildModel(parseSchema(SQL), platformWords(split));
    expect(whole.boxes.map((part) => part.id)).toEqual(["person", "thing", "place"]);
    expect(whole.lines).toHaveLength(3);
    expect(whole.notShown).toEqual([]);
    expect(whole.boxes[0].links).toEqual([{ to: "/b", label: "B" }]);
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
