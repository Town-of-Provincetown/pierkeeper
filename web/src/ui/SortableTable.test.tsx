import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Route, Routes, useLocation } from "react-router";
import { SortableTable, type SortableTableColumn, type TableSort } from "./SortableTable";
import { columnsStorageKey, densityStorageKey } from "./tablePreferences";

interface PersonRow {
  id: string;
  name: string;
  mooring: string;
  vessels: number;
  balanceCents: number | null;
  joinedOn: Date | null;
  commercial: boolean;
  status: "Active" | "Waitlisted" | "No account";
}

const SAMPLE_ROWS: PersonRow[] = [
  {
    id: "p-1",
    name: "Maria Costa",
    mooring: "M-10",
    vessels: 2,
    balanceCents: 12000,
    joinedOn: new Date("2025-04-01T00:00:00Z"),
    commercial: false,
    status: "Active",
  },
  {
    id: "p-2",
    name: "Ana Silva",
    mooring: "M-2",
    vessels: 0,
    balanceCents: 0,
    joinedOn: new Date("2024-06-15T00:00:00Z"),
    commercial: true,
    status: "Waitlisted",
  },
  {
    id: "p-3",
    name: "Luis Reyes",
    mooring: "",
    vessels: 1,
    balanceCents: null,
    joinedOn: null,
    commercial: false,
    status: "No account",
  },
];

function createColumns(onInspect?: (row: PersonRow) => void): SortableTableColumn<PersonRow>[] {
  return [
    {
      key: "name",
      label: "Name",
      locked: true,
      sortable: true,
      sortValue: (row) => row.name,
      render: (row) => row.name,
    },
    {
      key: "mooring",
      label: "Mooring",
      sortable: true,
      sortValue: (row) => row.mooring || null,
      render: (row) => row.mooring || "—",
    },
    {
      key: "vessels",
      label: "Vessels",
      sortable: true,
      tabular: true,
      align: "right",
      sortValue: (row) => row.vessels,
      render: (row) => String(row.vessels),
    },
    {
      key: "balance",
      label: "Balance",
      sortable: true,
      tabular: true,
      align: "right",
      sortValue: (row) => row.balanceCents,
      render: (row) =>
        row.balanceCents == null ? "—" : `$${(row.balanceCents / 100).toFixed(2)}`,
    },
    {
      key: "joinedOn",
      label: "Joined",
      sortable: true,
      defaultVisible: false,
      sortValue: (row) => row.joinedOn,
      render: (row) => (row.joinedOn ? row.joinedOn.toISOString().slice(0, 10) : "—"),
    },
    {
      key: "commercial",
      label: "Commercial",
      sortable: true,
      defaultVisible: false,
      sortValue: (row) => row.commercial,
      render: (row) => (row.commercial ? "Yes" : "No"),
    },
    {
      key: "status",
      label: "Status",
      sortable: false,
      render: (row) => (
        <span className="inline-flex items-center gap-2">
          <span>{row.status}</span>
          {onInspect && (
            <button
              type="button"
              onClick={() => onInspect(row)}
              className="rounded border border-tideline-line px-1.5 py-0.5 text-xs"
            >
              Quick note
            </button>
          )}
        </span>
      ),
    },
  ];
}

function LocationSpy() {
  const location = useLocation();
  return <div data-testid="route-path">{location.pathname}</div>;
}

describe("SortableTable", () => {
  const originalInnerWidth = window.innerWidth;
  const originalMatchMedia = window.matchMedia;

  beforeEach(() => {
    window.localStorage.clear();
    Object.defineProperty(window, "innerWidth", {
      value: 1440,
      writable: true,
      configurable: true,
    });
    delete (window as { matchMedia?: unknown }).matchMedia;
  });

  afterEach(() => {
    Object.defineProperty(window, "innerWidth", {
      value: originalInnerWidth,
      writable: true,
      configurable: true,
    });
    if (originalMatchMedia) {
      Object.defineProperty(window, "matchMedia", {
        value: originalMatchMedia,
        writable: true,
        configurable: true,
      });
    } else {
      delete (window as { matchMedia?: unknown }).matchMedia;
    }
    vi.restoreAllMocks();
  });

  it("enforces single-line cells, sticky header, and sticky primary column", () => {
    render(
      <SortableTable
        label="People"
        columns={createColumns()}
        rows={SAMPLE_ROWS}
        getRowId={(r) => r.id}
        selectable
        maxHeight="24rem"
      />,
    );

    const table = screen.getByRole("table", { name: "People" });
    expect(table.parentElement?.style.maxHeight).toBe("24rem");

    const headerCells = within(table).getAllByRole("columnheader");
    expect(headerCells[0]).toHaveAttribute("data-sticky-col", "true");
    expect(headerCells[0].className).toContain("sticky");
    expect(headerCells[0].className).toContain("top-0");
    expect(headerCells[0].className).toContain("left-0");

    expect(headerCells[1]).toHaveAttribute("data-sticky-col", "true");
    expect(headerCells[1].className).toContain("sticky");
    expect(headerCells[1].className).toContain("left-11");
    expect(headerCells[1].className).toContain("whitespace-nowrap");

    const dataRows = within(table).getAllByRole("row").slice(1);
    const firstRowCells = within(dataRows[0]).getAllByRole("cell");
    expect(firstRowCells[0].className).toContain("sticky");
    expect(firstRowCells[1].className).toContain("sticky");
    expect(firstRowCells[1].className).toContain("whitespace-nowrap");
  });

  it("supports uncontrolled client-side sorting with ascending, descending, natural, and null-last behavior", async () => {
    const user = userEvent.setup();
    render(
      <SortableTable
        label="People"
        storageKey="client-sort"
        columns={createColumns()}
        rows={SAMPLE_ROWS}
        getRowId={(r) => r.id}
      />,
    );

    const table = screen.getByRole("table", { name: "People" });
    const nameHeader = within(table).getByRole("columnheader", { name: /Name/ });
    const mooringHeader = within(table).getByRole("columnheader", { name: /Mooring/ });
    const vesselsHeader = within(table).getByRole("columnheader", { name: /Vessels/ });
    const statusHeader = within(table).getByRole("columnheader", { name: "Status" });

    expect(nameHeader).toHaveAttribute("aria-sort", "none");
    expect(statusHeader).not.toHaveAttribute("aria-sort");

    // Click Name -> ascending
    await user.click(within(nameHeader).getByRole("button", { name: /Name/ }));
    expect(nameHeader).toHaveAttribute("aria-sort", "ascending");
    expect(nameHeader).toHaveTextContent("↑");
    let bodyRows = within(table).getAllByRole("row").slice(1);
    expect(bodyRows.map((r) => within(r).getAllByRole("cell")[0].textContent)).toEqual([
      "Ana Silva",
      "Luis Reyes",
      "Maria Costa",
    ]);

    // Click Name again -> descending
    await user.click(within(nameHeader).getByRole("button", { name: /Name/ }));
    expect(nameHeader).toHaveAttribute("aria-sort", "descending");
    expect(nameHeader).toHaveTextContent("↓");
    bodyRows = within(table).getAllByRole("row").slice(1);
    expect(bodyRows.map((r) => within(r).getAllByRole("cell")[0].textContent)).toEqual([
      "Maria Costa",
      "Luis Reyes",
      "Ana Silva",
    ]);

    // Natural sort on Mooring with empty value staying last
    await user.click(within(mooringHeader).getByRole("button", { name: /Mooring/ }));
    bodyRows = within(table).getAllByRole("row").slice(1);
    expect(bodyRows.map((r) => within(r).getAllByRole("cell")[1].textContent)).toEqual([
      "M-2",
      "M-10",
      "—",
    ]);

    // Numeric sort on Vessels (0 stays distinct and sorts first ascending)
    await user.click(within(vesselsHeader).getByRole("button", { name: /Vessels/ }));
    bodyRows = within(table).getAllByRole("row").slice(1);
    expect(bodyRows.map((r) => within(r).getAllByRole("cell")[2].textContent)).toEqual([
      "0",
      "1",
      "2",
    ]);
  });

  it("supports controlled server-side sorting without reordering rows locally", async () => {
    const user = userEvent.setup();
    const onSortChange = vi.fn();
    let currentSort: TableSort = { key: "name", direction: "asc" };

    const { rerender } = render(
      <SortableTable
        label="People"
        columns={createColumns()}
        rows={SAMPLE_ROWS}
        getRowId={(r) => r.id}
        sort={currentSort}
        onSortChange={(next) => {
          onSortChange(next);
          currentSort = next;
        }}
      />,
    );

    const table = screen.getByRole("table", { name: "People" });
    // Caller-supplied order is preserved even though sort says name asc.
    const bodyRows = within(table).getAllByRole("row").slice(1);
    expect(bodyRows.map((r) => within(r).getAllByRole("cell")[0].textContent)).toEqual([
      "Maria Costa",
      "Ana Silva",
      "Luis Reyes",
    ]);

    await user.click(screen.getByRole("button", { name: /Name/ }));
    expect(onSortChange).toHaveBeenCalledWith({ key: "name", direction: "desc" });

    rerender(
      <SortableTable
        label="People"
        columns={createColumns()}
        rows={SAMPLE_ROWS}
        getRowId={(r) => r.id}
        sort={{ key: "name", direction: "desc" }}
        onSortChange={onSortChange}
      />,
    );
    expect(screen.getByRole("columnheader", { name: /Name/ })).toHaveAttribute(
      "aria-sort",
      "descending",
    );

    await user.click(screen.getByRole("button", { name: /Balance/ }));
    expect(onSortChange).toHaveBeenLastCalledWith({ key: "balance", direction: "asc" });
  });

  it("persists row density in localStorage per storageKey", async () => {
    const user = userEvent.setup();
    const { unmount } = render(
      <SortableTable
        label="People"
        storageKey="people-index"
        columns={createColumns()}
        rows={SAMPLE_ROWS}
        getRowId={(r) => r.id}
      />,
    );

    const table = screen.getByRole("table", { name: "People" });
    expect(table).toHaveAttribute("data-density", "comfortable");
    expect(screen.getByRole("button", { name: "Comfortable" })).toHaveAttribute("aria-pressed", "true");

    await user.click(screen.getByRole("button", { name: "Compact" }));
    expect(table).toHaveAttribute("data-density", "compact");
    expect(screen.getByRole("button", { name: "Compact" })).toHaveAttribute("aria-pressed", "true");
    expect(window.localStorage.getItem(densityStorageKey("people-index"))).toBe("compact");

    unmount();

    render(
      <SortableTable
        label="People"
        storageKey="people-index"
        columns={createColumns()}
        rows={SAMPLE_ROWS}
        getRowId={(r) => r.id}
      />,
    );
    expect(screen.getByRole("table", { name: "People" })).toHaveAttribute("data-density", "compact");
  });

  it("renders saved-view tabs, search, filters, and clears selection when switching tabs", async () => {
    const user = userEvent.setup();
    const onViewChange = vi.fn();

    render(
      <SortableTable
        label="People"
        storageKey="people-views"
        columns={createColumns()}
        rows={SAMPLE_ROWS}
        getRowId={(r) => r.id}
        getRowLabel={(r) => r.name}
        selectable
        views={[
          { key: "all", label: "All", count: 3 },
          { key: "waiting", label: "Waiting", count: 1 },
        ]}
        defaultView="all"
        onViewChange={onViewChange}
        searchPlaceholder="Search name or mooring"
        searchPredicate={(row, q) =>
          row.name.toLowerCase().includes(q.toLowerCase()) ||
          row.mooring.toLowerCase().includes(q.toLowerCase())
        }
        filters={
          <label>
            <span className="sr-only">Account filter</span>
            <select aria-label="Account filter" defaultValue="">
              <option value="">All accounts</option>
              <option value="active">Active</option>
            </select>
          </label>
        }
      />,
    );

    const tablist = screen.getByRole("tablist", { name: "Saved views" });
    expect(within(tablist).getByRole("tab", { name: /All/ })).toHaveAttribute("aria-selected", "true");
    expect(screen.getByRole("combobox", { name: "Account filter" })).toBeInTheDocument();

    // Search filters rows client-side when searchPredicate is provided
    await user.type(screen.getByRole("searchbox", { name: "Search People" }), "Silva");
    expect(screen.getByText("Ana Silva")).toBeInTheDocument();
    expect(screen.queryByText("Maria Costa")).not.toBeInTheDocument();

    await user.clear(screen.getByRole("searchbox", { name: "Search People" }));
    expect(screen.getByText("Maria Costa")).toBeInTheDocument();

    // Select a row, then switch tabs -> selection clears
    await user.click(screen.getByRole("checkbox", { name: "Select Maria Costa" }));
    expect(screen.getByRole("status")).toHaveTextContent("1 selected");

    await user.click(within(tablist).getByRole("tab", { name: /Waiting/ }));
    expect(onViewChange).toHaveBeenCalledWith("waiting");
    expect(within(tablist).getByRole("tab", { name: /Waiting/ })).toHaveAttribute("aria-selected", "true");
    expect(screen.queryByRole("status")).not.toBeInTheDocument();
  });

  it("supports accessible Columns chooser: lock primary, show/hide, keyboard & drag reorder, aria-live, Reset, Done, Escape, and focus restore", async () => {
    const user = userEvent.setup();
    const { unmount } = render(
      <SortableTable
        label="People"
        storageKey="people-columns"
        columns={createColumns()}
        rows={SAMPLE_ROWS}
        getRowId={(r) => r.id}
      />,
    );

    const columnsBtn = screen.getByRole("button", { name: "Columns" });
    expect(columnsBtn).toHaveAttribute("aria-expanded", "false");

    await user.click(columnsBtn);
    expect(columnsBtn).toHaveAttribute("aria-expanded", "true");

    const panel = screen.getByRole("region", { name: "Choose columns" });
    const liveStatus = within(panel).getByRole("status");
    expect(liveStatus).toHaveAttribute("aria-live", "polite");

    // Primary column is locked visible and disabled
    const nameCheckbox = within(panel).getByRole("checkbox", { name: /Name/ });
    expect(nameCheckbox).toBeChecked();
    expect(nameCheckbox).toBeDisabled();
    expect(within(panel).getByText("Always visible")).toBeInTheDocument();

    // Default hidden column ("Joined") can be shown
    const joinedCheckbox = within(panel).getByRole("checkbox", { name: /Joined/ });
    expect(joinedCheckbox).not.toBeChecked();
    await user.click(joinedCheckbox);
    expect(joinedCheckbox).toBeChecked();
    expect(liveStatus).toHaveTextContent("Showed Joined column.");
    expect(screen.getByRole("columnheader", { name: /Joined/ })).toBeInTheDocument();

    // Hide Mooring column
    const mooringCheckbox = within(panel).getByRole("checkbox", { name: /Mooring/ });
    await user.click(mooringCheckbox);
    expect(mooringCheckbox).not.toBeChecked();
    expect(liveStatus).toHaveTextContent("Hid Mooring column.");
    expect(screen.queryByRole("columnheader", { name: /Mooring/ })).not.toBeInTheDocument();

    // Keyboard reorder: move Balance up one position (above Vessels)
    await user.click(within(panel).getByRole("button", { name: "Move Balance up" }));
    expect(liveStatus).toHaveTextContent("Moved Balance to position 3 of 7.");

    const tableHeadersAfterMove = screen
      .getAllByRole("columnheader")
      .map((th) => th.textContent?.replace(/[↑↓↕]/g, "").trim());
    expect(tableHeadersAfterMove.slice(0, 4)).toEqual(["Name", "Balance", "Vessels", "Joined"]);

    // Drag and drop reorder: drag Status onto Vessels
    const columnsList = within(panel).getByRole("list", { name: "Table columns" });
    const listItems = within(columnsList).getAllByRole("listitem");
    const statusLi = listItems.find((li) => li.textContent?.includes("Status"))!;
    const vesselsLi = listItems.find((li) => li.textContent?.includes("Vessels"))!;
    const vesselsIndex = listItems.indexOf(vesselsLi);

    fireEvent.dragStart(statusLi);
    fireEvent.dragOver(vesselsLi);
    fireEvent.drop(vesselsLi);
    expect(liveStatus).toHaveTextContent(`Moved Status to position ${vesselsIndex + 1} of 7.`);

    // Done closes panel and restores focus to Columns trigger
    await user.click(within(panel).getByRole("button", { name: "Done" }));
    expect(screen.queryByRole("region", { name: "Choose columns" })).not.toBeInTheDocument();
    expect(columnsBtn).toHaveAttribute("aria-expanded", "false");
    expect(columnsBtn).toHaveFocus();

    // Persisted in localStorage across remount
    const rawSaved = window.localStorage.getItem(columnsStorageKey("people-columns"));
    expect(rawSaved).toBeTruthy();
    unmount();

    render(
      <SortableTable
        label="People"
        storageKey="people-columns"
        columns={createColumns()}
        rows={SAMPLE_ROWS}
        getRowId={(r) => r.id}
      />,
    );
    expect(screen.queryByRole("columnheader", { name: /Mooring/ })).not.toBeInTheDocument();
    expect(screen.getByRole("columnheader", { name: /Joined/ })).toBeInTheDocument();

    // Open again, Reset to default, and close with Escape -> restores focus
    const columnsBtn2 = screen.getByRole("button", { name: "Columns" });
    await user.click(columnsBtn2);
    const panel2 = screen.getByRole("region", { name: "Choose columns" });
    await user.click(within(panel2).getByRole("button", { name: "Reset to default" }));
    expect(within(panel2).getByRole("status")).toHaveTextContent("Columns reset to default.");
    expect(screen.getByRole("columnheader", { name: /Mooring/ })).toBeInTheDocument();
    expect(screen.queryByRole("columnheader", { name: /Joined/ })).not.toBeInTheDocument();

    await user.keyboard("{Escape}");
    expect(screen.queryByRole("region", { name: "Choose columns" })).not.toBeInTheDocument();
    expect(columnsBtn2).toHaveFocus();
  });

  it("preserves unsaved column draft and offers Retry when saving fails", async () => {
    const user = userEvent.setup();
    let shouldFail = true;
    const onColumnsSave = vi.fn(async () => {
      if (shouldFail) {
        throw new Error("Could not store column preferences.");
      }
    });

    render(
      <SortableTable
        label="People"
        storageKey="people-save-error"
        columns={createColumns()}
        rows={SAMPLE_ROWS}
        getRowId={(r) => r.id}
        onColumnsSave={onColumnsSave}
      />,
    );

    await user.click(screen.getByRole("button", { name: "Columns" }));
    const panel = screen.getByRole("region", { name: "Choose columns" });

    // Toggle Joined while save fails
    await user.click(within(panel).getByRole("checkbox", { name: /Joined/ }));
    const alert = await within(panel).findByRole("alert");
    expect(alert).toHaveTextContent("Could not store column preferences.");
    expect(within(panel).getByRole("checkbox", { name: /Joined/ })).toBeChecked();

    // Clicking Done while failing keeps panel open with draft preserved
    await user.click(within(panel).getByRole("button", { name: "Done" }));
    expect(screen.getByRole("region", { name: "Choose columns" })).toBeInTheDocument();
    expect(within(panel).getByRole("checkbox", { name: /Joined/ })).toBeChecked();

    // Retry succeeds and Done closes
    shouldFail = false;
    await user.click(within(panel).getByRole("button", { name: "Retry" }));
    await waitFor(() => expect(within(panel).queryByRole("alert")).not.toBeInTheDocument());

    await user.click(within(panel).getByRole("button", { name: "Done" }));
    expect(screen.queryByRole("region", { name: "Choose columns" })).not.toBeInTheDocument();
  });

  it("handles row selection, indeterminate header checkbox, Clear button, and keeps clicks separate from row navigation", async () => {
    const user = userEvent.setup();
    const onInspect = vi.fn();
    const onBulkExport = vi.fn();

    render(
      <MemoryRouter initialEntries={["/people"]}>
        <Routes>
          <Route
            path="/people"
            element={
              <SortableTable
                label="People"
                columns={createColumns(onInspect)}
                rows={SAMPLE_ROWS}
                getRowId={(r) => r.id}
                getRowLabel={(r) => r.name}
                getRowHref={(r) => `/people/${r.id}`}
                selectable
                bulkActions={(selectedIds, clear) => (
                  <button
                    type="button"
                    onClick={() => {
                      onBulkExport(selectedIds);
                      clear();
                    }}
                  >
                    Export selected
                  </button>
                )}
              />
            }
          />
          <Route path="/people/:id" element={<LocationSpy />} />
        </Routes>
      </MemoryRouter>,
    );

    const headerCheckbox = screen.getByRole("checkbox", {
      name: "Select every row on this page",
    }) as HTMLInputElement;
    expect(headerCheckbox.checked).toBe(false);
    expect(headerCheckbox.indeterminate).toBe(false);

    // Select one row -> indeterminate header + action bar
    const mariaCheckbox = screen.getByRole("checkbox", { name: "Select Maria Costa" });
    await user.click(mariaCheckbox);
    expect(headerCheckbox.indeterminate).toBe(true);
    expect(headerCheckbox.checked).toBe(false);
    const statusBar = screen.getByRole("status");
    expect(statusBar).toHaveTextContent("1 selected");

    // Clicking Quick note button inside row does NOT navigate
    await user.click(screen.getAllByRole("button", { name: "Quick note" })[0]);
    expect(onInspect).toHaveBeenCalledWith(SAMPLE_ROWS[0]);
    expect(screen.getByRole("table", { name: "People" })).toBeInTheDocument();

    // Header checkbox selects every row on this page
    await user.click(headerCheckbox);
    expect(headerCheckbox.checked).toBe(true);
    expect(headerCheckbox.indeterminate).toBe(false);
    expect(screen.getByRole("status")).toHaveTextContent("3 selected");

    // Clear button clears selection
    await user.click(within(screen.getByRole("status")).getByRole("button", { name: "Clear" }));
    expect(screen.queryByRole("status")).not.toBeInTheDocument();
    expect(headerCheckbox.checked).toBe(false);

    // Re-select via header, run bulk action
    await user.click(headerCheckbox);
    await user.click(screen.getByRole("button", { name: "Export selected" }));
    expect(onBulkExport).toHaveBeenCalledWith(["p-1", "p-2", "p-3"]);
    expect(screen.queryByRole("status")).not.toBeInTheDocument();

    // Clicking a non-interactive cell navigates to the row's detail page
    const row = screen.getByRole("row", { name: /Ana Silva/ });
    await user.click(within(row).getByRole("cell", { name: "M-2" }));
    expect(await screen.findByTestId("route-path")).toHaveTextContent("/people/p-2");
  });

  it("opens rows via onRowOpen callback when used outside a Router", async () => {
    const user = userEvent.setup();
    const onRowOpen = vi.fn();

    render(
      <SortableTable
        label="People"
        columns={createColumns()}
        rows={SAMPLE_ROWS}
        getRowId={(r) => r.id}
        onRowOpen={onRowOpen}
      />,
    );

    await user.click(screen.getByRole("button", { name: "Maria Costa" }));
    expect(onRowOpen).toHaveBeenCalledWith(SAMPLE_ROWS[0]);
  });

  it("hides desktop-only Columns, checkboxes, and bulk bar at 390 px and renders stacked cards", async () => {
    const user = userEvent.setup();
    const onRowOpen = vi.fn();

    render(
      <SortableTable
        label="People"
        storageKey="people-responsive"
        columns={createColumns()}
        rows={SAMPLE_ROWS}
        getRowId={(r) => r.id}
        getRowLabel={(r) => r.name}
        onRowOpen={onRowOpen}
        selectable
        defaultSelectedIds={["p-1"]}
        bulkActions={<button type="button">Bulk action</button>}
      />,
    );

    // Desktop at 1440 px shows Columns, checkboxes, and bulk bar
    expect(screen.getByRole("button", { name: "Columns" })).toBeInTheDocument();
    expect(screen.getByRole("checkbox", { name: "Select every row on this page" })).toBeInTheDocument();
    expect(screen.getByRole("status")).toHaveTextContent("1 selected");

    // Resize to 390 px mobile
    Object.defineProperty(window, "innerWidth", {
      value: 390,
      writable: true,
      configurable: true,
    });
    act(() => {
      window.dispatchEvent(new Event("resize"));
    });

    await waitFor(() => {
      expect(screen.queryByRole("button", { name: "Columns" })).not.toBeInTheDocument();
    });
    expect(screen.queryByRole("checkbox", { name: "Select every row on this page" })).not.toBeInTheDocument();
    expect(screen.queryByRole("checkbox", { name: "Select Maria Costa" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Bulk action" })).not.toBeInTheDocument();
    expect(screen.queryByRole("table")).not.toBeInTheDocument();

    const list = screen.getByRole("list", { name: "People" });
    expect(within(list).getAllByRole("listitem")).toHaveLength(3);
    await user.click(within(list).getByRole("button", { name: "Maria Costa" }));
    expect(onRowOpen).toHaveBeenCalledWith(SAMPLE_ROWS[0]);
  });

  it("supports custom renderMobileCard at 390 px and loading, error, and empty states", async () => {
    const user = userEvent.setup();
    const onRetry = vi.fn();

    Object.defineProperty(window, "innerWidth", {
      value: 390,
      writable: true,
      configurable: true,
    });

    const { rerender } = render(
      <SortableTable
        label="People"
        columns={createColumns()}
        rows={SAMPLE_ROWS}
        getRowId={(r) => r.id}
        renderMobileCard={(row) => <div data-testid={`card-${row.id}`}>{row.name} card</div>}
      />,
    );

    expect(screen.getByTestId("card-p-1")).toHaveTextContent("Maria Costa card");

    rerender(
      <SortableTable
        label="People"
        columns={createColumns()}
        rows={[]}
        getRowId={(r) => r.id}
        loading
      />,
    );
    expect(screen.getByRole("status")).toHaveTextContent("Loading people…");

    rerender(
      <SortableTable
        label="People"
        columns={createColumns()}
        rows={[]}
        getRowId={(r) => r.id}
        error="Could not load people."
        onRetry={onRetry}
      />,
    );
    expect(screen.getByRole("alert")).toHaveTextContent("Could not load people.");
    await user.click(screen.getByRole("button", { name: "Retry" }));
    expect(onRetry).toHaveBeenCalledTimes(1);

    rerender(
      <SortableTable
        label="People"
        columns={createColumns()}
        rows={[]}
        getRowId={(r) => r.id}
        emptyMessage="No people found."
      />,
    );
    expect(screen.getByText("No people found.")).toBeInTheDocument();
  });

  it("sorts Date and boolean columns, tolerates corrupt or unavailable localStorage, and supports controlled props", async () => {
    const user = userEvent.setup();
    window.localStorage.setItem(columnsStorageKey("edge-table"), "{not-valid-json");
    window.localStorage.setItem(densityStorageKey("edge-table"), "invalid-density");

    const onDensityChange = vi.fn();
    const onSelectionChange = vi.fn();
    const onViewChange = vi.fn();
    const onSearchChange = vi.fn();

    const cols: SortableTableColumn<PersonRow>[] = [
      {
        key: "name",
        label: "Name",
        locked: true,
        sortable: true,
        render: (r) => r.name,
      },
      {
        key: "joinedOn",
        label: "Joined",
        sortable: true,
        sortValue: (r) => r.joinedOn,
        render: (r) => (r.joinedOn ? r.joinedOn.toISOString().slice(0, 10) : "—"),
      },
      {
        key: "commercial",
        label: "Commercial",
        sortable: true,
        sortValue: (r) => r.commercial,
        render: (r) => (r.commercial ? "Yes" : "No"),
      },
    ];

    const { rerender } = render(
      <SortableTable
        label="People"
        storageKey="edge-table"
        columns={cols}
        rows={SAMPLE_ROWS}
        getRowId={(r) => r.id}
        getRowLabel={(r) => r.name}
        density="comfortable"
        onDensityChange={onDensityChange}
        views={[
          { key: "all", label: "All", count: 3 },
          { key: "commercial", label: "Commercial", count: 1 },
        ]}
        activeView="all"
        onViewChange={onViewChange}
        searchValue=""
        onSearchChange={onSearchChange}
        selectable
        selectedIds={["p-1"]}
        onSelectionChange={onSelectionChange}
      />,
    );

    // Date ascending -> Ana (2024), Maria (2025), Luis (null last)
    await user.click(screen.getByRole("button", { name: /Joined/ }));
    let bodyRows = screen.getAllByRole("row").slice(1);
    expect(bodyRows.map((r) => within(r).getAllByRole("cell")[2].textContent)).toEqual([
      "2024-06-15",
      "2025-04-01",
      "—",
    ]);

    // Boolean ascending -> false rows first, true row last
    await user.click(screen.getByRole("button", { name: /Commercial/ }));
    bodyRows = screen.getAllByRole("row").slice(1);
    expect(bodyRows.map((r) => within(r).getAllByRole("cell")[3].textContent)).toEqual([
      "No",
      "No",
      "Yes",
    ]);

    // Controlled density
    await user.click(screen.getByRole("button", { name: "Compact" }));
    expect(onDensityChange).toHaveBeenCalledWith("compact");

    // Controlled search
    await user.type(screen.getByRole("searchbox", { name: "Search People" }), "a");
    expect(onSearchChange).toHaveBeenCalledWith("a");

    // Switching controlled activeView clears controlled selection
    rerender(
      <SortableTable
        label="People"
        storageKey="edge-table"
        columns={cols}
        rows={SAMPLE_ROWS}
        getRowId={(r) => r.id}
        getRowLabel={(r) => r.name}
        density="compact"
        onDensityChange={onDensityChange}
        views={[
          { key: "all", label: "All", count: 3 },
          { key: "commercial", label: "Commercial", count: 1 },
        ]}
        activeView="commercial"
        onViewChange={onViewChange}
        searchValue="a"
        onSearchChange={onSearchChange}
        selectable
        selectedIds={["p-1"]}
        onSelectionChange={onSelectionChange}
      />,
    );
    expect(onSelectionChange).toHaveBeenCalledWith([]);
  });

  it("detects phone width via matchMedia and handles localStorage write failures gracefully", async () => {
    const user = userEvent.setup();
    vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
      throw new Error("QuotaExceededError");
    });

    Object.defineProperty(window, "matchMedia", {
      writable: true,
      configurable: true,
      value: vi.fn().mockImplementation((query: string) => ({
        matches: query.includes("max-width: 767px"),
        media: query,
        addEventListener: vi.fn(),
        removeEventListener: vi.fn(),
      })),
    });

    const { unmount } = render(
      <SortableTable
        label="People"
        storageKey="quota-test"
        columns={createColumns()}
        rows={SAMPLE_ROWS}
        getRowId={(r) => r.id}
        getRowHref={(r) => `/people/${r.id}`}
      />,
    );

    // Phone list rendered via matchMedia even though innerWidth is 1440
    expect(screen.getByRole("list", { name: "People" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Columns" })).not.toBeInTheDocument();
    unmount();

    // Switch matchMedia back to desktop and verify localStorage error surfaces in Columns chooser
    Object.defineProperty(window, "matchMedia", {
      writable: true,
      configurable: true,
      value: vi.fn().mockImplementation((query: string) => ({
        matches: false,
        media: query,
        addEventListener: vi.fn(),
        removeEventListener: vi.fn(),
      })),
    });

    render(
      <SortableTable
        label="People"
        storageKey="quota-test"
        columns={createColumns()}
        rows={SAMPLE_ROWS}
        getRowId={(r) => r.id}
      />,
    );

    await user.click(screen.getByRole("button", { name: "Columns" }));
    const panel = screen.getByRole("region", { name: "Choose columns" });
    await user.click(within(panel).getByRole("checkbox", { name: /Joined/ }));
    expect(within(panel).getByRole("alert")).toHaveTextContent("QuotaExceededError");
  });

  it("hydrates serverPreferences without clobbering in-flight edits and skips unsupported schemaVersion", async () => {
    const user = userEvent.setup();
    const { rerender } = render(
      <SortableTable
        label="People"
        storageKey="people-hydrate"
        columns={createColumns()}
        rows={SAMPLE_ROWS}
        getRowId={(r) => r.id}
        serverPreferences={null}
      />,
    );

    // Unsupported schemaVersion != 1 is ignored cleanly.
    rerender(
      <SortableTable
        label="People"
        storageKey="people-hydrate"
        columns={createColumns()}
        rows={SAMPLE_ROWS}
        getRowId={(r) => r.id}
        serverPreferences={{
          schemaVersion: 2,
          columns: { order: ["name", "status"], hidden: ["mooring"] },
          density: "compact",
        }}
      />,
    );
    expect(screen.getByRole("table", { name: "People" })).toHaveAttribute("data-density", "comfortable");
    expect(screen.getByRole("columnheader", { name: /Mooring/ })).toBeInTheDocument();

    // Valid schemaVersion 1 hydrates columns and density.
    rerender(
      <SortableTable
        label="People"
        storageKey="people-hydrate"
        columns={createColumns()}
        rows={SAMPLE_ROWS}
        getRowId={(r) => r.id}
        serverPreferences={{
          schemaVersion: 1,
          columns: {
            order: ["name", "status", "mooring", "vessels", "balance", "joinedOn", "commercial"],
            hidden: ["mooring"],
          },
          density: "compact",
        }}
      />,
    );

    const table = screen.getByRole("table", { name: "People" });
    expect(table).toHaveAttribute("data-density", "compact");
    const headers = within(table)
      .getAllByRole("columnheader")
      .map((th) => th.textContent?.replace(/[↑↓↕]/g, "").trim());
    expect(headers).toEqual(["Name", "Status", "Vessels", "Balance", "Joined", "Commercial"]);

    // In-flight user edits on a fresh table are NOT clobbered when serverPreferences arrives later.
    const { rerender: rerenderInflight } = render(
      <SortableTable
        label="People 2"
        storageKey="people-inflight"
        columns={createColumns()}
        rows={SAMPLE_ROWS}
        getRowId={(r) => r.id}
        serverPreferences={null}
      />,
    );
    const secondToolbar = screen.getByRole("table", { name: "People 2" }).parentElement!.parentElement!;
    await user.click(within(secondToolbar).getByRole("button", { name: "Compact" }));
    await user.click(within(secondToolbar).getByRole("button", { name: "Columns" }));
    const panel = within(secondToolbar).getByRole("region", { name: "Choose columns" });
    await user.click(within(panel).getByRole("checkbox", { name: /Joined/ }));

    // Late hydration payload tries to set comfortable & hide Joined, but dirtyRef preserves user edits.
    rerenderInflight(
      <SortableTable
        label="People 2"
        storageKey="people-inflight"
        columns={createColumns()}
        rows={SAMPLE_ROWS}
        getRowId={(r) => r.id}
        serverPreferences={{
          schemaVersion: 1,
          columns: {
            order: ["name", "status", "mooring", "vessels", "balance", "joinedOn", "commercial"],
            hidden: ["joinedOn", "commercial"],
          },
          density: "comfortable",
        }}
      />,
    );
    expect(within(secondToolbar).getByRole("table", { name: "People 2" })).toHaveAttribute(
      "data-density",
      "compact",
    );
    expect(within(secondToolbar).getByRole("columnheader", { name: /Joined/ })).toBeInTheDocument();
  });

  it("calls onColumnsReset (not onColumnsSave) and clears localStorage on Reset to default, with Retry on reset error", async () => {
    const user = userEvent.setup();
    const onColumnsSave = vi.fn(async () => undefined);
    let failReset = true;
    const onColumnsReset = vi.fn(async () => {
      if (failReset) {
        throw new Error("Could not reset table preferences.");
      }
    });

    render(
      <SortableTable
        label="People"
        storageKey="people-reset"
        columns={createColumns()}
        rows={SAMPLE_ROWS}
        getRowId={(r) => r.id}
        onColumnsSave={onColumnsSave}
        onColumnsReset={onColumnsReset}
      />,
    );

    await user.click(screen.getByRole("button", { name: "Columns" }));
    const panel = screen.getByRole("region", { name: "Choose columns" });
    await user.click(within(panel).getByRole("checkbox", { name: /Joined/ }));
    await waitFor(() => expect(onColumnsSave).toHaveBeenCalledTimes(1));
    expect(window.localStorage.getItem(columnsStorageKey("people-reset"))).toBeTruthy();

    await user.click(within(panel).getByRole("button", { name: "Reset to default" }));
    await waitFor(() => expect(onColumnsReset).toHaveBeenCalledTimes(1));
    expect(onColumnsSave).toHaveBeenCalledTimes(1);
    expect(window.localStorage.getItem(columnsStorageKey("people-reset"))).toBeNull();
    expect(await within(panel).findByRole("alert")).toHaveTextContent("Could not reset table preferences.");

    failReset = false;
    await user.click(within(panel).getByRole("button", { name: "Retry" }));
    await waitFor(() => expect(onColumnsReset).toHaveBeenCalledTimes(2));
    expect(onColumnsSave).toHaveBeenCalledTimes(1);
    await waitFor(() => expect(within(panel).queryByRole("alert")).not.toBeInTheDocument());

    // Clicking Done right after Reset to default closes the panel WITHOUT calling onColumnsSave or writing localStorage.
    await user.click(within(panel).getByRole("button", { name: "Done" }));
    expect(screen.queryByRole("region", { name: "Choose columns" })).not.toBeInTheDocument();
    expect(onColumnsSave).toHaveBeenCalledTimes(1);
    expect(window.localStorage.getItem(columnsStorageKey("people-reset"))).toBeNull();

    // Reset to default -> toggle a column -> Done SHOULD call onColumnsSave and persist to localStorage.
    await user.click(screen.getByRole("button", { name: "Columns" }));
    const panel2 = screen.getByRole("region", { name: "Choose columns" });
    await user.click(within(panel2).getByRole("button", { name: "Reset to default" }));
    await waitFor(() => expect(onColumnsReset).toHaveBeenCalledTimes(3));
    expect(onColumnsSave).toHaveBeenCalledTimes(1);
    await user.click(within(panel2).getByRole("checkbox", { name: /Joined/ }));
    await waitFor(() => expect(onColumnsSave).toHaveBeenCalledTimes(2));
    await user.click(within(panel2).getByRole("button", { name: "Done" }));
    expect(screen.queryByRole("region", { name: "Choose columns" })).not.toBeInTheDocument();
    expect(onColumnsSave).toHaveBeenCalledTimes(3);
    expect(window.localStorage.getItem(columnsStorageKey("people-reset"))).toBeTruthy();
  });

  it("renders toolbar-level preferencesError alert with Retry button", async () => {
    const user = userEvent.setup();
    const onRetryPreferences = vi.fn();

    render(
      <SortableTable
        label="People"
        storageKey="people-pref-error"
        columns={createColumns()}
        rows={SAMPLE_ROWS}
        getRowId={(r) => r.id}
        preferencesError="Could not load table preferences."
        onRetryPreferences={onRetryPreferences}
      />,
    );

    const alert = screen.getByRole("alert");
    expect(alert).toHaveTextContent("Could not load table preferences.");
    await user.click(within(alert).getByRole("button", { name: "Retry" }));
    expect(onRetryPreferences).toHaveBeenCalledTimes(1);
  });

  it("hides table/phone body, table-only controls, bulk selection bar, and footer when hideBody is true while keeping views, search, filters, toolbarEnd, and preferencesError mounted and preserving indeterminate selection", async () => {
    const user = userEvent.setup();
    const onRetryPreferences = vi.fn();

    const baseProps = {
      label: "Moorings",
      storageKey: "moorings-hide-body",
      columns: createColumns(),
      rows: SAMPLE_ROWS,
      getRowId: (r: PersonRow) => r.id,
      selectable: true,
      defaultSelectedIds: ["p-1"],
      views: [
        { key: "all", label: "All", count: 3 },
        { key: "waiting", label: "Waiting", count: 1 },
      ],
      defaultView: "all",
      searchValue: "",
      onSearchChange: vi.fn(),
      filters: (
        <select aria-label="Field filter">
          <option value="">All fields</option>
        </select>
      ),
      preferencesError: "Could not save preferences.",
      onRetryPreferences,
      footer: <nav aria-label="Pagination">Page 1</nav>,
    };

    const { rerender } = render(
      <SortableTable {...baseProps} toolbarEnd={<button type="button">Map</button>} hideBody={false} />,
    );

    const selectAllBefore = screen.getByRole("checkbox", {
      name: "Select every row on this page",
    }) as HTMLInputElement;
    expect(selectAllBefore.checked).toBe(false);
    expect(selectAllBefore.indeterminate).toBe(true);
    expect(screen.getByRole("button", { name: "Comfortable" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Compact" })).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Columns" }));
    expect(screen.getByRole("region", { name: "Choose columns" })).toBeInTheDocument();

    // Switch to Map (hideBody=true): table-only controls and Choose columns hide, while toolbar/alerts stay mounted.
    rerender(
      <SortableTable {...baseProps} toolbarEnd={<button type="button">Map</button>} hideBody={true} />,
    );

    expect(screen.getByRole("tablist", { name: "Saved views" })).toBeInTheDocument();
    expect(screen.getByRole("searchbox", { name: "Search Moorings" })).toBeInTheDocument();
    expect(screen.getByRole("combobox", { name: "Field filter" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Map" })).toBeInTheDocument();
    expect(screen.getByRole("alert")).toHaveTextContent("Could not save preferences.");
    expect(screen.queryByRole("button", { name: "Comfortable" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Compact" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Columns" })).not.toBeInTheDocument();
    expect(screen.queryByRole("region", { name: "Choose columns" })).not.toBeInTheDocument();
    expect(screen.queryByRole("table")).not.toBeInTheDocument();
    expect(screen.queryByRole("list", { name: "Moorings" })).not.toBeInTheDocument();
    expect(screen.queryByRole("status")).not.toBeInTheDocument();
    expect(screen.queryByRole("navigation", { name: "Pagination" })).not.toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Retry" }));
    expect(onRetryPreferences).toHaveBeenCalledTimes(1);

    // Return to List (hideBody=false): Choose columns stays closed and select-all stays indeterminate.
    rerender(
      <SortableTable
        {...baseProps}
        preferencesError={null}
        toolbarEnd={<button type="button">List</button>}
        hideBody={false}
      />,
    );

    expect(screen.getByRole("table", { name: "Moorings" })).toBeInTheDocument();
    expect(screen.getByRole("status")).toHaveTextContent("1 selected");
    expect(screen.getByRole("navigation", { name: "Pagination" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Comfortable" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Compact" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Columns" })).toHaveAttribute("aria-expanded", "false");
    expect(screen.queryByRole("region", { name: "Choose columns" })).not.toBeInTheDocument();

    const selectAllAfter = screen.getByRole("checkbox", {
      name: "Select every row on this page",
    }) as HTMLInputElement;
    expect(selectAllAfter.checked).toBe(false);
    expect(selectAllAfter.indeterminate).toBe(true);

    // Toggling showColumnsChooser false -> true while in List mode also resets Choose columns.
    await user.click(screen.getByRole("button", { name: "Columns" }));
    expect(screen.getByRole("region", { name: "Choose columns" })).toBeInTheDocument();
    rerender(
      <SortableTable
        {...baseProps}
        preferencesError={null}
        toolbarEnd={<button type="button">List</button>}
        showColumnsChooser={false}
        hideBody={false}
      />,
    );
    expect(screen.queryByRole("region", { name: "Choose columns" })).not.toBeInTheDocument();
    rerender(
      <SortableTable
        {...baseProps}
        preferencesError={null}
        toolbarEnd={<button type="button">List</button>}
        showColumnsChooser={true}
        hideBody={false}
      />,
    );
    expect(screen.queryByRole("region", { name: "Choose columns" })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Columns" })).toHaveAttribute("aria-expanded", "false");

    // Loading remount also preserves select-all indeterminate state.
    rerender(
      <SortableTable
        {...baseProps}
        preferencesError={null}
        toolbarEnd={<button type="button">List</button>}
        loading={true}
        hideBody={false}
      />,
    );
    expect(screen.queryByRole("table")).not.toBeInTheDocument();
    rerender(
      <SortableTable
        {...baseProps}
        preferencesError={null}
        toolbarEnd={<button type="button">List</button>}
        loading={false}
        hideBody={false}
      />,
    );
    const selectAllAfterLoading = screen.getByRole("checkbox", {
      name: "Select every row on this page",
    }) as HTMLInputElement;
    expect(selectAllAfterLoading.checked).toBe(false);
    expect(selectAllAfterLoading.indeterminate).toBe(true);

    // At 390 px with hideBody and an error, phone cards stay hidden while error alert + toolbar controls render.
    Object.defineProperty(window, "innerWidth", {
      value: 390,
      writable: true,
      configurable: true,
    });
    act(() => {
      window.dispatchEvent(new Event("resize"));
    });
    const onRetry = vi.fn();
    rerender(
      <SortableTable
        label="Moorings"
        storageKey="moorings-hide-body"
        columns={createColumns()}
        rows={SAMPLE_ROWS}
        getRowId={(r) => r.id}
        views={[
          { key: "all", label: "All", count: 3 },
          { key: "waiting", label: "Waiting", count: 1 },
        ]}
        defaultView="all"
        searchValue=""
        onSearchChange={vi.fn()}
        toolbarEnd={<button type="button">List</button>}
        error="Could not load moorings."
        onRetry={onRetry}
        hideBody={true}
      />,
    );
    await waitFor(() => expect(screen.queryByRole("table")).not.toBeInTheDocument());
    expect(screen.queryByRole("list", { name: "Moorings" })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "List" })).toBeInTheDocument();
    const errorAlert = screen.getByRole("alert");
    expect(errorAlert).toHaveTextContent("Could not load moorings.");
    await user.click(within(errorAlert).getByRole("button", { name: "Retry" }));
    expect(onRetry).toHaveBeenCalledTimes(1);

    // When hideBody is true with no search, filters, or toolbarEnd, no table-only toolbar renders.
    rerender(
      <SortableTable
        label="Moorings"
        storageKey="moorings-hide-body"
        columns={createColumns()}
        rows={SAMPLE_ROWS}
        getRowId={(r) => r.id}
        hideBody={true}
      />,
    );
    expect(screen.queryByRole("group", { name: "Row density" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Columns" })).not.toBeInTheDocument();
    expect(screen.queryByRole("searchbox")).not.toBeInTheDocument();
  });
});
