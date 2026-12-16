import { StrictMode, createElement, useEffect } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Route, Routes, useNavigate } from "react-router";
import { ContextSlugCtx } from "../tenant/context";
import {
  BULK_SELECTION_TTL_MS,
  buildBulkRestoreNavigation,
  bulkHandoffStorageKey,
  bulkRestoreStorageKey,
  clearBulkSelectionHandoff,
  clearBulkSelectionRestore,
  createBulkSelectionHandoff,
  readBulkSelectionHandoff,
  readBulkSelectionRestore,
  useBulkDirectorySelection,
  type BulkSelectionHandoff,
} from "./bulkSelection";

interface SampleMeta {
  label: string;
  permitId?: string | null;
}

describe("bulkSelection", () => {
  beforeEach(() => {
    window.sessionStorage.clear();
  });

  afterEach(() => {
    vi.restoreAllMocks();
    window.sessionStorage.clear();
  });

  it("creates, reads from router state, falls back to sessionStorage, and clears handoffs", () => {
    const now = 1_700_000_000_000;
    const { handoff, locationState } = createBulkSelectionHandoff<SampleMeta>({
      tenantSlug: "provincetown",
      directory: "people",
      action: "send_invoices",
      selectedRowIds: ["u1", "u2", "u1"],
      metaByRowId: {
        u1: { label: "Alice" },
        u2: { label: "Bob" },
        u3: { label: "Ignored unselected" },
      },
      returnTo: "/console/users?q=bob&page=2",
      fallbackReturnTo: "/console/users",
      nowMs: now,
    });

    expect(handoff.selectedRowIds).toEqual(["u1", "u2"]);
    expect(handoff.metaByRowId).toEqual({
      u1: { label: "Alice" },
      u2: { label: "Bob" },
    });
    expect(handoff.returnTo).toBe("/console/users?q=bob&page=2");

    // Router state takes precedence when present.
    const fromState = readBulkSelectionHandoff<SampleMeta>(
      "send_invoices",
      "provincetown",
      locationState,
      { nowMs: now + 1000 },
    );
    expect(fromState).toEqual(handoff);

    // Falls back to sessionStorage when router state is absent (e.g. page reload).
    const fromStorage = readBulkSelectionHandoff<SampleMeta>(
      "send_invoices",
      "provincetown",
      null,
      { nowMs: now + 1000 },
    );
    expect(fromStorage).toEqual(handoff);

    clearBulkSelectionHandoff("send_invoices", "provincetown");
    expect(
      readBulkSelectionHandoff<SampleMeta>("send_invoices", "provincetown", null, {
        nowMs: now + 1000,
      }),
    ).toBeNull();
  });

  it("rejects cross-tenant handoffs, expired TTL payloads, wrong actions, and malformed JSON", () => {
    const now = 1_700_000_000_000;
    const { handoff, locationState } = createBulkSelectionHandoff<SampleMeta>({
      tenantSlug: "provincetown",
      directory: "permits",
      action: "send_invoices",
      selectedRowIds: ["a3"],
      returnTo: "/console/permits?tab=permits",
      fallbackReturnTo: "/console/permits?tab=permits",
      nowMs: now,
    });

    // Cross-tenant rejection in router state and sessionStorage.
    expect(
      readBulkSelectionHandoff("send_invoices", "wellfleet", locationState, { nowMs: now + 10 }),
    ).toBeNull();
    expect(
      readBulkSelectionHandoff("send_invoices", null, locationState, { nowMs: now + 10 }),
    ).toBeNull();

    // Tampered storage entry under another town's key with wrong tenantSlug is rejected.
    window.sessionStorage.setItem(
      bulkHandoffStorageKey("wellfleet", "send_invoices"),
      JSON.stringify(handoff),
    );
    expect(
      readBulkSelectionHandoff("send_invoices", "wellfleet", null, { nowMs: now + 10 }),
    ).toBeNull();

    // Wrong action rejected.
    expect(
      readBulkSelectionHandoff("send_message", "provincetown", locationState, { nowMs: now + 10 }),
    ).toBeNull();

    // Expired TTL rejected and cleared from storage.
    expect(
      readBulkSelectionHandoff("send_invoices", "provincetown", locationState, {
        nowMs: now + BULK_SELECTION_TTL_MS + 1,
      }),
    ).toBeNull();
    expect(
      readBulkSelectionHandoff("send_invoices", "provincetown", null, {
        nowMs: now + BULK_SELECTION_TTL_MS + 1,
      }),
    ).toBeNull();
    expect(
      window.sessionStorage.getItem(bulkHandoffStorageKey("provincetown", "send_invoices")),
    ).toBeNull();

    // Malformed JSON cleared safely.
    window.sessionStorage.setItem(
      bulkHandoffStorageKey("provincetown", "send_invoices"),
      "{not-json",
    );
    expect(readBulkSelectionHandoff("send_invoices", "provincetown", null)).toBeNull();
    expect(
      window.sessionStorage.getItem(bulkHandoffStorageKey("provincetown", "send_invoices")),
    ).toBeNull();
  });

  it("enforces isSafeInternalPath on returnTo for handoff creation, reading, and restore navigation", () => {
    const now = 1_700_000_000_000;
    const unsafePaths = [
      "//evil.test/steal",
      "https://evil.test/steal",
      "/\\evil.test",
      "javascript:alert(1)",
      "relative/no-leading-slash",
    ];

    for (const badPath of unsafePaths) {
      const { handoff } = createBulkSelectionHandoff({
        tenantSlug: "provincetown",
        directory: "people",
        action: "send_invoices",
        selectedRowIds: ["u1"],
        returnTo: badPath,
        fallbackReturnTo: "/console/users",
        nowMs: now,
      });
      expect(handoff.returnTo).toBe("/console/users");

      const tampered: BulkSelectionHandoff = { ...handoff, returnTo: badPath };
      expect(
        readBulkSelectionHandoff(
          "send_invoices",
          "provincetown",
          { bulkHandoff: tampered },
          { nowMs: now },
        ),
      ).toBeNull();

      const restoreNav = buildBulkRestoreNavigation(tampered, "/console/users", { nowMs: now });
      expect(restoreNav.to).toBe("/console/users");
    }
  });

  it("handles sessionStorage quota and security exceptions without crashing", () => {
    const setSpy = vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
      throw new DOMException("QuotaExceededError", "QuotaExceededError");
    });
    const getSpy = vi.spyOn(Storage.prototype, "getItem").mockImplementation(() => {
      throw new DOMException("SecurityError", "SecurityError");
    });
    const removeSpy = vi.spyOn(Storage.prototype, "removeItem").mockImplementation(() => {
      throw new DOMException("SecurityError", "SecurityError");
    });

    const { handoff, locationState } = createBulkSelectionHandoff({
      tenantSlug: "provincetown",
      directory: "people",
      action: "send_invoices",
      selectedRowIds: ["u1"],
      returnTo: "/console/users",
      fallbackReturnTo: "/console/users",
    });

    expect(setSpy).toHaveBeenCalled();
    expect(readBulkSelectionHandoff("send_invoices", "provincetown", locationState)).toEqual(
      handoff,
    );
    expect(readBulkSelectionHandoff("send_invoices", "provincetown", null)).toBeNull();
    expect(getSpy).toHaveBeenCalled();

    expect(() => clearBulkSelectionHandoff("send_invoices", "provincetown")).not.toThrow();
    expect(() => clearBulkSelectionRestore("people", "provincetown")).not.toThrow();
    expect(removeSpy).toHaveBeenCalled();
  });

  it("round-trips restore payloads across StrictMode mounts, clears storage after commit, and caches cross-page metadata", async () => {
    const now = Date.now();
    const { handoff } = createBulkSelectionHandoff<SampleMeta>({
      tenantSlug: "provincetown",
      directory: "permits",
      action: "send_invoices",
      selectedRowIds: ["a3", "permit-p6"],
      metaByRowId: {
        a3: { label: "Permit #M-3", permitId: "p3" },
        "permit-p6": { label: "Permit #OLD-9", permitId: "p6" },
      },
      returnTo: "/console/permits?tab=permits&page=2",
      fallbackReturnTo: "/console/permits?tab=permits",
      nowMs: now,
    });

    const restoreNav = buildBulkRestoreNavigation(handoff, "/console/permits?tab=permits", {
      nowMs: now,
    });
    expect(restoreNav.to).toBe("/console/permits?tab=permits&page=2");
    expect(
      readBulkSelectionRestore<SampleMeta>("permits", "provincetown", null, { nowMs: now }),
    ).toMatchObject({
      directory: "permits",
      selectedRowIds: ["a3", "permit-p6"],
    });

    function DirectoryProbe({
      rows,
    }: {
      rows: { id: string; label: string; permitId: string | null }[];
    }) {
      const sel = useBulkDirectorySelection<SampleMeta>("permits");
      const navigate = useNavigate();

      useEffect(() => {
        sel.rememberRows(
          rows,
          (r) => r.id,
          (r) => ({ label: r.label, permitId: r.permitId }),
        );
      }, [rows, sel.rememberRows]);

      return createElement(
        "div",
        null,
        createElement("output", { "data-testid": "selected" }, sel.selectedIds.join(",")),
        createElement("output", { "data-testid": "restored" }, String(sel.hasRestoredSelection)),
        createElement("output", { "data-testid": "meta" }, JSON.stringify(sel.getSelectedMeta())),
        createElement(
          "button",
          {
            type: "button",
            onClick: () => sel.setSelectedIds([...sel.selectedIds, "a9"]),
          },
          "Add a9",
        ),
        createElement(
          "button",
          {
            type: "button",
            onClick: () => sel.clearSelection(),
          },
          "Clear",
        ),
        createElement(
          "button",
          {
            type: "button",
            onClick: () =>
              navigate("/console/permits?tab=permits", { state: restoreNav.state }),
          },
          "Re-restore",
        ),
      );
    }

    const user = userEvent.setup();
    const page2Rows = [{ id: "a9", label: "Permit #M-9", permitId: "p9" }];

    // Mount inside React StrictMode reading from sessionStorage fallback (no router state).
    const { unmount } = render(
      createElement(
        StrictMode,
        null,
        createElement(
          ContextSlugCtx,
          { value: "provincetown" },
          createElement(
            MemoryRouter,
            { initialEntries: ["/console/permits?tab=permits&page=2"] },
            createElement(
              Routes,
              null,
              createElement(Route, {
                path: "/console/permits",
                element: createElement(DirectoryProbe, { rows: page2Rows }),
              }),
            ),
          ),
        ),
      ),
    );

    expect(screen.getByTestId("selected").textContent).toBe("a3,permit-p6");
    expect(screen.getByTestId("restored").textContent).toBe("true");
    expect(JSON.parse(screen.getByTestId("meta").textContent ?? "{}")).toEqual({
      a3: { label: "Permit #M-3", permitId: "p3" },
      "permit-p6": { label: "Permit #OLD-9", permitId: "p6" },
    });

    // One-shot restore key is cleared from sessionStorage after commit.
    await waitFor(() => {
      expect(
        window.sessionStorage.getItem(bulkRestoreStorageKey("provincetown", "permits")),
      ).toBeNull();
    });

    // Adding a page-2 row keeps page-1 restored metadata alongside page-2 remembered metadata.
    await user.click(screen.getByRole("button", { name: "Add a9" }));
    expect(screen.getByTestId("selected").textContent).toBe("a3,permit-p6,a9");
    expect(JSON.parse(screen.getByTestId("meta").textContent ?? "{}")).toEqual({
      a3: { label: "Permit #M-3", permitId: "p3" },
      "permit-p6": { label: "Permit #OLD-9", permitId: "p6" },
      a9: { label: "Permit #M-9", permitId: "p9" },
    });

    await user.click(screen.getByRole("button", { name: "Clear" }));
    expect(screen.getByTestId("selected").textContent).toBe("");

    // In-place navigation with fresh bulkRestore restores selection cleanly.
    await user.click(screen.getByRole("button", { name: "Re-restore" }));
    expect(screen.getByTestId("selected").textContent).toBe("a3,permit-p6");

    unmount();

    // A fresh navigation with no router state starts with empty selection because sessionStorage was cleared.
    act(() => {
      render(
        createElement(
          ContextSlugCtx,
          { value: "provincetown" },
          createElement(
            MemoryRouter,
            { initialEntries: ["/console/permits?tab=permits"] },
            createElement(
              Routes,
              null,
              createElement(Route, {
                path: "/console/permits",
                element: createElement(DirectoryProbe, { rows: page2Rows }),
              }),
            ),
          ),
        ),
      );
    });
    expect(screen.getByTestId("selected").textContent).toBe("");
    expect(screen.getByTestId("restored").textContent).toBe("false");
  });
});
