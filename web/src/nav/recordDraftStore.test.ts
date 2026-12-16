import { createElement } from "react";
import { describe, expect, it, vi } from "vitest";
import { act, render, screen } from "@testing-library/react";
import { ContextSlugCtx } from "../tenant/context";
import {
  createRecordDraftStore,
  RecordDraftProvider,
  scopeRecordDraftKey,
  useOptionalRecordDraftStore,
  useRecordDraft,
  useRecordDraftStore,
} from "./recordDraftStore";

describe("recordDraftStore", () => {
  it("scopes record keys by townSlug and falls back to root", () => {
    expect(scopeRecordDraftKey("provincetown", "mooring:m-1")).toBe("provincetown:mooring:m-1");
    expect(scopeRecordDraftKey("truro-ma", "mooring:m-1")).toBe("truro-ma:mooring:m-1");
    expect(scopeRecordDraftKey("", "mooring:m-1")).toBe("root:mooring:m-1");
    expect(scopeRecordDraftKey(null, "application:a-1")).toBe("root:application:a-1");
    expect(scopeRecordDraftKey(undefined, "application:a-1")).toBe("root:application:a-1");
  });

  it("isolates records across towns, manages placement drafts, and records commits", () => {
    const store = createRecordDraftStore();
    const listener = vi.fn();
    const unsubscribe = store.subscribe(listener);

    store.setDraft("provincetown", "mooring:m-1", {
      mooringFields: { editing: true, values: { notes: "PT note" }, dirty: true },
    });
    store.setDraft("truro-ma", "mooring:m-1", {
      mooringFields: { editing: true, values: { notes: "TR note" }, dirty: true },
    });
    expect(listener).toHaveBeenCalledTimes(2);
    expect(store.getDraft("provincetown", "mooring:m-1")?.mooringFields?.values.notes).toBe("PT note");
    expect(store.getDraft("truro-ma", "mooring:m-1")?.mooringFields?.values.notes).toBe("TR note");

    store.setPlacementDraft("provincetown", "mooring:m-1", {
      active: true,
      kind: "mooring",
      recordId: "m-1",
      label: "Move mooring M-1",
      point: { lng: -70.18, lat: 42.05 },
      radiusM: 15,
      valid: true,
      validating: false,
      reasons: [],
      message: null,
      submitError: null,
      submitting: false,
    });
    expect(store.getDraft("provincetown", "mooring:m-1")?.placement?.point).toEqual({
      lng: -70.18,
      lat: 42.05,
    });

    // Clearing placement keeps other draft sections intact.
    store.setPlacementDraft("provincetown", "mooring:m-1", null);
    expect(store.getDraft("provincetown", "mooring:m-1")?.placement).toBeUndefined();
    expect(store.getDraft("provincetown", "mooring:m-1")?.mooringFields?.values.notes).toBe("PT note");

    // Clearing absent placement is a no-op.
    const callsBeforeNoop = listener.mock.calls.length;
    store.setPlacementDraft("provincetown", "mooring:m-1", null);
    expect(listener).toHaveBeenCalledTimes(callsBeforeNoop);

    // Clearing placement on a record with only placement removes the entry completely.
    store.setPlacementDraft("provincetown", "mooring:m-2", {
      active: true,
      kind: "mooring",
      recordId: "m-2",
      label: "Move mooring M-2",
      point: null,
      radiusM: 15,
      valid: null,
      validating: false,
      reasons: [],
      message: null,
      submitError: null,
      submitting: false,
    });
    store.setPlacementDraft("provincetown", "mooring:m-2", null);
    expect(store.getDraft("provincetown", "mooring:m-2")).toBeUndefined();

    // Recording a commit clears placement, preserves field drafts, and bumps committedRevision.
    store.setPlacementDraft("provincetown", "mooring:m-1", {
      active: true,
      kind: "mooring",
      recordId: "m-1",
      label: "Move mooring M-1",
      point: { lng: -70.181, lat: 42.051 },
      radiusM: 15,
      valid: true,
      validating: false,
      reasons: [],
      message: null,
      submitError: null,
      submitting: false,
    });
    store.recordCommitted("provincetown", "mooring:m-1", {
      geom: { type: "Point", coordinates: [-70.181, 42.051] },
    });
    const afterCommit = store.getDraft("provincetown", "mooring:m-1");
    expect(afterCommit?.placement).toBeNull();
    expect(afterCommit?.committedRevision).toBe(1);
    expect(afterCommit?.committedGeom).toEqual({
      type: "Point",
      coordinates: [-70.181, 42.051],
    });
    expect(afterCommit?.mooringFields?.values.notes).toBe("PT note");

    // clearDraft removes entry; deleting an already-absent key does not emit.
    store.clearDraft("truro-ma", "mooring:m-1");
    expect(store.getDraft("truro-ma", "mooring:m-1")).toBeUndefined();
    const callsBeforeAbsentClear = listener.mock.calls.length;
    store.clearDraft("truro-ma", "mooring:m-1");
    expect(listener).toHaveBeenCalledTimes(callsBeforeAbsentClear);

    // reset empties map and does not emit when already empty.
    store.reset();
    expect(store.getSnapshot().size).toBe(0);
    const callsAfterReset = listener.mock.calls.length;
    store.reset();
    expect(listener).toHaveBeenCalledTimes(callsAfterReset);

    unsubscribe();
  });

  it("handles React hooks inside and outside RecordDraftProvider cleanly", () => {
    function OutsideProbe() {
      const store = useOptionalRecordDraftStore();
      const { draft, setDraft, setFieldDraft, setPlacementDraft, clearDraft, recordCommitted } =
        useRecordDraft("mooring:m-1");
      return createElement(
        "div",
        null,
        createElement("span", { "data-testid": "has-store" }, String(Boolean(store))),
        createElement("span", { "data-testid": "outside-draft" }, String(draft)),
        createElement(
          "button",
          {
            type: "button",
            onClick: () => {
              setDraft({ committedRevision: 2 });
              setFieldDraft({});
              setPlacementDraft(null);
              recordCommitted();
              clearDraft();
            },
          },
          "Trigger noops",
        ),
      );
    }

    const outside = render(createElement(OutsideProbe));
    expect(screen.getByTestId("has-store")).toHaveTextContent("false");
    expect(screen.getByTestId("outside-draft")).toHaveTextContent("undefined");
    act(() => screen.getByRole("button", { name: "Trigger noops" }).click());
    outside.unmount();

    function ThrowProbe() {
      useRecordDraftStore();
      return null;
    }
    expect(() => render(createElement(ThrowProbe))).toThrow(
      "useRecordDraftStore must run inside RecordDraftProvider.",
    );

    function InsideProbe({ recordKey }: { recordKey: string | null }) {
      const { townSlug, draft, setFieldDraft, setPlacementDraft, recordCommitted, clearDraft } =
        useRecordDraft(recordKey);
      return createElement(
        "div",
        null,
        createElement("span", { "data-testid": "slug" }, townSlug ?? "root"),
        createElement(
          "span",
          { "data-testid": "note" },
          String(draft?.mooringFields?.values.notes ?? ""),
        ),
        createElement("span", { "data-testid": "rev" }, String(draft?.committedRevision ?? 0)),
        createElement(
          "button",
          {
            type: "button",
            onClick: () =>
              setFieldDraft({
                mooringFields: { editing: true, values: { notes: "Saved draft" }, dirty: true },
              }),
          },
          "Set field",
        ),
        createElement(
          "button",
          {
            type: "button",
            onClick: () =>
              setPlacementDraft({
                active: true,
                kind: "mooring",
                recordId: "m-1",
                label: "Move",
                point: null,
                radiusM: 15,
                valid: null,
                validating: false,
                reasons: [],
                message: null,
                submitError: null,
                submitting: false,
              }),
          },
          "Set place",
        ),
        createElement("button", { type: "button", onClick: () => recordCommitted() }, "Commit"),
        createElement("button", { type: "button", onClick: () => clearDraft() }, "Clear"),
      );
    }

    render(
      createElement(
        ContextSlugCtx,
        { value: "provincetown" },
        createElement(
          RecordDraftProvider,
          null,
          createElement(InsideProbe, { recordKey: "mooring:m-1" }),
        ),
      ),
    );
    expect(screen.getByTestId("slug")).toHaveTextContent("provincetown");
    act(() => screen.getByRole("button", { name: "Set field" }).click());
    expect(screen.getByTestId("note")).toHaveTextContent("Saved draft");
    act(() => screen.getByRole("button", { name: "Set place" }).click());
    act(() => screen.getByRole("button", { name: "Commit" }).click());
    expect(screen.getByTestId("rev")).toHaveTextContent("1");
    act(() => screen.getByRole("button", { name: "Clear" }).click());
    expect(screen.getByTestId("note")).toHaveTextContent("");
  });
});
