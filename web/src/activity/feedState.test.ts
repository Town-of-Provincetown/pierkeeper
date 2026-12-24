import { describe, expect, it } from "vitest";
import {
  ACTIVITY_GROUPS, CATEGORIES, DEFAULT_FILTERS, apiQuery, applyScope, byEventTime, countsQuery, dayHeading, filtersToQuery,
  foldRoutine, groupByDay, groupCount, isPastRange, mergeNew, queryToFilters, rangeBounds, sentenceParts, unseen, windowStart, type ActivityItem, type Filters,
} from "./feedState";

function item(id: number, occurredAt = "2026-10-09T15:00:00Z"): ActivityItem {
  return {
    id,
    occurredAt,
    recordedAt: occurredAt,
    kind: "application.submitted",
    category: "applications",
    prominence: "major",
    actorKind: "resident",
    actorName: "Jane Doe",
    subjectName: "Jane Doe",
    vesselName: "",
    summary: `Row ${id}`,
    link: "",
    detail: {},
  };
}

const now = new Date(2026, 9, 9, 12, 0, 0); // Fri Oct 9 2026, noon local

describe("windowStart", () => {
  it("starts 5 minutes before the newest recorded time", () => {
    expect(windowStart("2026-10-09T12:10:00.000Z")).toBe("2026-10-09T12:05:00.000Z");
  });
});

describe("the timeline", () => {
  it("sorts by the time of the event, in either order", () => {
    const rows = [item(3, "2026-10-09T10:00:00Z"), item(2, "2026-10-09T12:00:00Z"), item(1, "2026-10-09T11:00:00Z")];
    expect(byEventTime(rows, "newest").map((i) => i.id)).toEqual([2, 1, 3]);
    expect(byEventTime(rows, "oldest").map((i) => i.id)).toEqual([3, 1, 2]);
  });
  it("folds two or more routine rows in a row, and leaves one alone", () => {
    const minor = (id: number): ActivityItem => ({ ...item(id), prominence: "minor" });
    const blocks = foldRoutine([minor(6), minor(5), item(4), minor(3), item(2)]);
    expect(blocks.map((b) => (b.kind === "routine" ? b.items.map((i) => i.id) : b.item.id))).toEqual([[6, 5], 4, 3, 2]);
  });
  it("puts each category in one group and adds the counts", () => {
    const grouped = ACTIVITY_GROUPS.flatMap((g) => g.categories);
    expect([...grouped].sort()).toEqual(CATEGORIES.map((c) => c.key).sort());
    expect(groupCount(["payments", "sales"], { payments: 3, sales: 2, people: 9 })).toBe(5);
    expect(groupCount([], { payments: 3, people: 9 })).toBe(12);
  });
});

describe("mergeNew", () => {
  it("adds only new ids and keeps newest first", () => {
    const { items, added } = mergeNew([item(5), item(3)], [item(3), item(4), item(7)]);
    expect(items.map((i) => i.id)).toEqual([7, 5, 4, 3]);
    expect(added).toEqual([4, 7]);
  });
  it("keeps oldest first when asked", () => {
    const { items } = mergeNew([item(1), item(2)], [item(3)], "oldest");
    expect(items.map((i) => i.id)).toEqual([1, 2, 3]);
  });
  it("returns the same list when nothing is new", () => {
    const list = [item(2)];
    expect(mergeNew(list, [item(2)]).items).toBe(list);
  });
  it("replaces a row that changed and does not call it new", () => {
    const changed = { ...item(2), recordedAt: "2026-10-09T16:00:00Z", summary: "Changed" };
    const { items, added } = mergeNew([item(3), item(2)], [changed]);
    expect(items.map((i) => i.summary)).toEqual(["Row 3", "Changed"]);
    expect(added).toEqual([]);
  });
  it("unseen drops ids already shown and repeated ids", () => {
    expect(unseen([item(1)], [item(1), item(2), item(2)]).map((i) => i.id)).toEqual([2]);
  });
});

describe("day groups", () => {
  it("names today, yesterday and older days", () => {
    expect(dayHeading(new Date(2026, 9, 9, 8), now)).toBe("Today");
    expect(dayHeading(new Date(2026, 9, 8, 23), now)).toBe("Yesterday");
    expect(dayHeading(new Date(2026, 9, 7, 9), now)).toBe("Wed, Oct 7");
    expect(dayHeading(new Date(2025, 9, 7, 9), now)).toBe("Tue, Oct 7, 2025");
  });
  it("groups rows by local day in list order", () => {
    const groups = groupByDay(
      [
        item(3, new Date(2026, 9, 9, 10).toISOString()),
        item(2, new Date(2026, 9, 9, 9).toISOString()),
        item(1, new Date(2026, 9, 7, 9).toISOString()),
      ],
      now,
    );
    expect(groups.map((g) => [g.heading, g.items.length])).toEqual([["Today", 2], ["Wed, Oct 7", 1]]);
  });
});

describe("filters and the URL", () => {
  it("round-trips every filter", () => {
    const f: Filters = {
      range: "custom",
      from: "2026-10-01T08:00",
      to: "2026-10-02T17:30",
      categories: ["payments", "sales"],
      person: "p-1",
      vessel: "v-1",
      mooring: "m-1",
      permit: "pm-1",
      q: "ice",
      hideMinor: true,
      order: "oldest",
    };
    expect(queryToFilters(filtersToQuery(f))).toEqual(f);
  });
  it("writes nothing for the defaults and ignores unknown values", () => {
    expect(filtersToQuery(DEFAULT_FILTERS).toString()).toBe("");
    const f = queryToFilters(new URLSearchParams("range=week&cat=payments,nope&order=up"));
    expect(f.range).toBe("all");
    expect(f.categories).toEqual(["payments"]);
    expect(f.order).toBe("newest");
  });
});

describe("ranges and the request query", () => {
  it("today starts at local midnight and has no end", () => {
    const b = rangeBounds({ ...DEFAULT_FILTERS, range: "today" }, now);
    expect(b.from).toEqual(new Date(2026, 9, 9));
    expect(b.to).toBeUndefined();
  });
  it("yesterday is a past range; last 7 days is not", () => {
    expect(isPastRange({ ...DEFAULT_FILTERS, range: "yesterday" }, now)).toBe(true);
    expect(isPastRange({ ...DEFAULT_FILTERS, range: "7d" }, now)).toBe(false);
    expect(rangeBounds({ ...DEFAULT_FILTERS, range: "7d" }, now).from).toEqual(new Date(2026, 9, 3));
  });
  it("a custom range that ends in the past is past", () => {
    expect(isPastRange({ ...DEFAULT_FILTERS, range: "custom", from: "2026-10-01T08:00", to: "2026-10-01T09:00" }, now)).toBe(true);
    expect(isPastRange({ ...DEFAULT_FILTERS, range: "custom", from: "2026-10-01T08:00" }, now)).toBe(false);
  });
  it("builds the API query with ISO times, a comma list and minor=false", () => {
    const q = apiQuery(
      { ...DEFAULT_FILTERS, range: "today", categories: ["payments", "email"], hideMinor: true, q: "  ice ", order: "oldest" },
      now,
    );
    expect(q).toEqual({
      from: new Date(2026, 9, 9).toISOString(),
      categories: "payments,email",
      minor: false,
      q: "ice",
      order: "oldest",
    });
    expect(countsQuery({ ...DEFAULT_FILTERS, categories: ["payments"], person: "p" }, now)).toEqual({ person: "p" });
    expect(
      apiQuery({ ...DEFAULT_FILTERS, mooring: "m-1", permit: "pm-1", categories: ["permits"] }, now),
    ).toEqual({ mooring: "m-1", permit: "pm-1", categories: "permits" });
    expect(
      countsQuery({ ...DEFAULT_FILTERS, mooring: "m-1", permit: "pm-1", categories: ["permits"] }, now),
    ).toEqual({ mooring: "m-1", permit: "pm-1" });
  });
});

describe("sentenceParts", () => {
  it("links each name once, in sentence order", () => {
    const parts = sentenceParts("Pat Lee approved Jane Doe's Mooring permit for Sea Breeze", [
      { text: "Pat Lee", ref: "actor" },
      { text: "Jane Doe", ref: "subject" },
      { text: "Sea Breeze", ref: "vessel" },
    ]);
    expect(parts).toEqual([
      { text: "Pat Lee", ref: "actor" },
      { text: " approved " },
      { text: "Jane Doe", ref: "subject" },
      { text: "'s Mooring permit for " },
      { text: "Sea Breeze", ref: "vessel" },
    ]);
  });
  it("links the same person once and skips missing names", () => {
    const parts = sentenceParts("Jane Doe paid. Jane Doe smiled.", [
      { text: "Jane Doe", ref: "actor" },
      { text: "Jane Doe", ref: "subject" },
      { text: "", ref: "vessel" },
      { text: "Nobody", ref: "vessel" },
    ]);
    expect(parts).toEqual([{ text: "Jane Doe", ref: "actor" }, { text: " paid. Jane Doe smiled." }]);
  });
});

describe("applyScope", () => {
  it("locks person, vessel, mooring, and permit scopes onto filters without clearing other filters", () => {
    const base: Filters = { ...DEFAULT_FILTERS, categories: ["permits"], q: "M-114" };
    expect(applyScope(base, { kind: "mooring", id: "m-1" })).toEqual({ ...base, mooring: "m-1" });
    expect(applyScope(base, { kind: "permit", id: "pm-1" })).toEqual({ ...base, permit: "pm-1" });
    expect(applyScope(base, { kind: "vessel", id: "v-1" })).toEqual({ ...base, vessel: "v-1" });
    expect(applyScope(base, { kind: "person", id: "u-1" })).toEqual({ ...base, person: "u-1" });
    expect(applyScope(base)).toBe(base);
  });
});
