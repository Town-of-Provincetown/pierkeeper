import { describe, expect, it } from "vitest";
import { bestMatches, prepare, typingErrors } from "./bestMatch";

const list = prepare([
  { label: "Sea Breeze MS1234", details: ["MS1234", "Dana Lee"] },
  { label: "Sea Breeze 123456", details: ["123456", "Pat O'Brien"] },
  { label: "Chelsea Morning", details: ["Jo Shore"] },
  { label: "Seaward", details: ["US-ABC12345"] },
  { label: "Dana Lee", details: ["dana@example.com", "+15085550100"] },
  { label: "José Peña", details: ["jp@example.com"] },
  { label: "Kestrel", details: [], removed: true },
  { label: "Kestrel II", details: [] },
]);
const labels = (typed: string, max = 8) => bestMatches(list, typed, max).map((m) => m.record.label);

describe("bestMatches", () => {
  it.each([
    // A whole word, then a start of a word, then the middle of one.
    ["sea", ["Sea Breeze 123456", "Sea Breeze MS1234", "Seaward", "Chelsea Morning"]],
    ["breeze ms", ["Sea Breeze MS1234"]],
    ["1234", ["Sea Breeze 123456", "Sea Breeze MS1234", "Seaward"]],
    // The person comes before the vessel of that person.
    ["dana", ["Dana Lee", "Sea Breeze MS1234"]],
    ["seabreeze", ["Sea Breeze 123456", "Sea Breeze MS1234"]],
    ["ms 1234", ["Sea Breeze MS1234"]],
    ["obrien", ["Sea Breeze 123456"]],
    ["508-555", ["Dana Lee"]],
    ["jose pena", ["José Peña"]],
    // Typing errors: wrong, missing, extra and exchanged letters.
    ["braeze", ["Sea Breeze 123456", "Sea Breeze MS1234"]],
    ["seawrd", ["Seaward"]],
    ["kestrrel ii", ["Kestrel II"]],
    ["dnaa", ["Dana Lee"]],
    // A removed vessel comes after one that is here.
    ["kest", ["Kestrel II", "Kestrel"]],
    // A wrong number or a short word finds nothing, and a sentence closes the list.
    ["ms1235", []],
    ["sxa", []],
    ["sea hit the pier", []],
    [" ", []],
  ])("%s", (typed, want) => expect(labels(typed)).toEqual(want));

  it("tells which letters match", () => {
    const marked = (typed: string) => {
      const [m] = bestMatches(list, typed, 1);
      return m.ranges.map(([from, to]) => m.record.label.slice(from, to));
    };
    expect(marked("ms12 bree")).toEqual(["Bree", "MS12"]);
    expect(marked("seabr")).toEqual(["Sea Br"]);
    expect(marked("pen")).toEqual(["Peñ"]);
    expect(marked("dnaa")).toEqual(["Dana"]);
  });

  it("stays fast in a large harbor", () => {
    const many = prepare(Array.from({ length: 10_000 }, (_, i) => ({ label: `Vessel Number ${i}`, details: [`MS${i}`, `Owner Person${i}`] })));
    const start = performance.now();
    expect(bestMatches(many, "vesel nubmer", 8)).toHaveLength(8);
    expect(performance.now() - start).toBeLessThan(1000);
  });
});

it("counts typing errors against a start of a word", () => {
  expect(typingErrors("brez", "breeze", 1)).toEqual({ errors: 1, length: 5 });
  expect(typingErrors("abcd", "wxyz", 2)).toBeNull();
});
