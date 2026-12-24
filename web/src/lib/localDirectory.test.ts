import { describe, expect, it } from "vitest";
import { localDirectory, type LocalDirectorySpec } from "./localDirectory";
import type { IndexUrlState } from "./indexUrlState";

type Row = { id: number; name: string; kind: string; checked: string | null };
type View = "all" | "checked";
type Sort = "name" | "checked";

const rows: Row[] = [
  { id: 1, name: "Bravo", kind: "can", checked: "2026-02-01" },
  { id: 2, name: "alpha", kind: "nun", checked: null },
  { id: 3, name: "Charlie", kind: "can", checked: "2026-01-01" },
];
const spec: LocalDirectorySpec<Row, View, Sort, "kind"> = {
  views: { all: () => true, checked: (r) => r.checked !== null },
  filters: { kind: (r, value) => r.kind === value },
  searchText: (r) => [r.name],
  sorts: { name: (r) => r.name, checked: (r) => r.checked },
};
const base: IndexUrlState<View, Sort, "kind"> = { q: "", view: "all", filters: {}, sort: "name", dir: "asc", page: 1 };
const ids = (state: Partial<typeof base>, size?: number) =>
  localDirectory(rows, { ...base, ...state }, spec, size).items.map((r) => r.id);

describe("localDirectory", () => {
  it("sorts in both directions and keeps rows with no value last", () => {
    expect(ids({})).toEqual([2, 1, 3]);
    expect(ids({ dir: "desc" })).toEqual([3, 1, 2]);
    expect(ids({ sort: "checked" })).toEqual([3, 1, 2]);
    expect(ids({ sort: "checked", dir: "desc" })).toEqual([1, 3, 2]);
  });

  it("counts each view after the search and the filters", () => {
    expect(localDirectory(rows, { ...base, view: "checked" }, spec).meta.viewCounts).toEqual({ all: 3, checked: 2 });
    const found = localDirectory(rows, { ...base, q: " ALP ", filters: { kind: "nun" } }, spec);
    expect(found.items.map((r) => r.id)).toEqual([2]);
    expect(found.meta.viewCounts).toEqual({ all: 1, checked: 0 });
  });

  it("pages the rows, and shows the last page when the link names a page that is gone", () => {
    const second = localDirectory(rows, { ...base, page: 2 }, spec, 2);
    expect(second.items.map((r) => r.id)).toEqual([3]);
    expect(second.meta).toMatchObject({ page: 2, total: 3, from: 3, to: 3 });
    expect(localDirectory(rows, { ...base, page: 9 }, spec, 2).meta.page).toBe(2);
    expect(localDirectory([], base, spec).meta).toMatchObject({ page: 1, total: 0, from: 0, to: 0 });
  });
});
