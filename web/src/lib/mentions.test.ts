import { describe, expect, it } from "vitest";
import { mentionAt, mentions, splitMentions } from "./mentions";

const at = (text: string, linked?: string[]) => mentionAt(text, text.length, linked);

describe("mentionAt", () => {
  it("finds the name that a person types, with spaces in it", () => {
    expect(at("Towed @Sea Br")).toEqual({ start: 6, query: "Sea Br" });
    expect(at("@")).toEqual({ start: 0, query: "" });
  });
  it("leaves email addresses, other lines and long text alone", () => {
    expect(at("write to dana@example.com")).toBeNull();
    expect(at("@Sea\nnext")).toBeNull();
    expect(at("met @ the dock")).toBeNull();
    expect(at("@one two three four five")).toBeNull();
  });
  it("stops after a linked name", () => {
    expect(at("@Sea Breeze was", ["Sea Breeze"])).toBeNull();
    expect(at("@Sea Breeze and @Ca", ["Sea Breeze"])).toEqual({ start: 16, query: "Ca" });
  });
});

describe("splitMentions", () => {
  const sea = { id: "1", label: "Sea" };
  const breeze = { id: "2", label: "Sea Breeze" };
  it("links the longest whole name and keeps the text", () => {
    const parts = splitMentions("Saw @Sea Breeze, then @Sea. Not @Seaweed.", [sea, breeze]);
    expect(parts.filter((p) => p.record).map((p) => [p.text, p.record!.id])).toEqual([["@Sea Breeze", "2"], ["@Sea", "1"]]);
    expect(parts.map((p) => p.text).join("")).toBe("Saw @Sea Breeze, then @Sea. Not @Seaweed.");
  });
  it("keeps a name plain when two linked records have it", () => {
    expect(splitMentions("@Sea", [sea, { id: "3", label: "Sea" }]).some((p) => p.record)).toBe(false);
  });
  it("tells if the text still names a record", () => {
    expect(mentions("Saw @Sea Breeze.", "Sea Breeze")).toBe(true);
    expect(mentions("Saw @Sea Breez", "Sea Breeze")).toBe(false);
  });
});
