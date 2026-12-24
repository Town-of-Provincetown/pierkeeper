import { http, HttpResponse } from "msw";
import { useState } from "react";
import { Link } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { renderWithProviders, screen, waitFor, within } from "../test/renderWithProviders";
import { server } from "../test/server";
import { IndexPage, type IndexPageExport } from "../ui/IndexPage";

type Row = { id: string; name: string };
const ROWS: Row[] = [{ id: "r1", name: "Alpha" }, { id: "r2", name: "Bravo" }];
const PATH = "*/api/v1/admin/moorings/directory/export";

function Page({ exportCsv, total = 2 }: { exportCsv?: Partial<IndexPageExport>; total?: number }) {
  const [selected, setSelected] = useState<string[]>([]);
  return (
    <>
      <Link to="/other">Leave</Link>
      <IndexPage<Row>
        title="Moorings"
        items={total ? ROWS : []}
        meta={{ page: 1, pageSize: 25, total, from: 1, to: total, view: "all", sort: "name", dir: "asc", viewCounts: {} }}
        columns={[
          { key: "name", label: "Name", locked: true, render: (r) => r.name },
          { key: "depth", label: "Depth", defaultVisible: false, render: () => "4" },
          { key: "actions", label: "Actions", render: () => "Edit" },
        ]}
        getRowId={(r) => r.id}
        getRowLabel={(r) => r.name}
        selectable
        selectedIds={selected}
        onSelectionChange={setSelected}
        exportCsv={{
          path: "/admin/moorings/directory/export",
          noun: { one: "mooring", many: "moorings" },
          filters: { q: "west", view: "assigned", sortBy: "name", sortDir: "desc", criteria: { field: "f1" } },
          ...exportCsv,
        }}
      />
    </>
  );
}

function renderPage(page = <Page />) {
  return renderWithProviders(page, {
    route: "/list",
    routes: [{ path: "/list", element: page }, { path: "/other", element: <p>Another page</p> }],
  });
}

const saved: { name: string; blob: Blob }[] = [];
const { createObjectURL, revokeObjectURL } = URL;

beforeEach(() => {
  saved.length = 0;
  let last: Blob;
  URL.createObjectURL = (b) => { last = b as Blob; return "blob:test"; };
  URL.revokeObjectURL = () => {};
  vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(function (this: HTMLAnchorElement) {
    if (this.download) saved.push({ name: this.download, blob: last });
  });
});
afterEach(() => {
  vi.restoreAllMocks();
  Object.assign(URL, { createObjectURL, revokeObjectURL });
});

/** A server that answers when the test says so. */
function heldServer() {
  const bodies: Record<string, unknown>[] = [];
  const waiting: ((res: Response) => void)[] = [];
  server.use(
    http.post(PATH, async ({ request }) => {
      bodies.push((await request.json()) as Record<string, unknown>);
      return new Promise<Response>((resolve) => waiting.push(resolve)) as Promise<HttpResponse<string>>;
    }),
  );
  const csv = () =>
    HttpResponse.text("Name\r\nAlpha\r\n", { headers: { "Content-Disposition": 'attachment; filename="ptown-moorings.csv"' } });
  return { bodies, answer: (res: Response = csv()) => waiting.shift()!(res) };
}

async function exportFrom(user: ReturnType<typeof renderPage>["user"]) {
  await user.click(await screen.findByRole("button", { name: "Export" }));
  const dialog = screen.getByRole("dialog", { name: "Export moorings" });
  await user.click(within(dialog).getByRole("button", { name: "Export" }));
}

describe("CSV export of a list", () => {
  it("asks for the columns, sends the filters, and goes on when the person leaves the page", async () => {
    const held = heldServer();
    const { user } = renderPage();
    await user.click(await screen.findByRole("button", { name: "Export" }));
    const dialog = screen.getByRole("dialog", { name: "Export moorings" });
    expect(dialog).toHaveTextContent("The file holds the 2 moorings that this list shows on all its pages.");
    // The visible columns are ticked. A column with controls is not in the file.
    expect(within(dialog).getByRole("checkbox", { name: "Name" })).toBeChecked();
    expect(within(dialog).getByRole("checkbox", { name: "Depth" })).not.toBeChecked();
    expect(within(dialog).queryByRole("checkbox", { name: "Actions" })).not.toBeInTheDocument();
    await user.click(within(dialog).getByRole("button", { name: "Choose all" }));
    await user.click(within(dialog).getByRole("button", { name: "Export" }));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(await screen.findByText("Exporting moorings…")).toBeInTheDocument();

    await waitFor(() => expect(held.bodies).toHaveLength(1));
    expect(held.bodies[0]).toEqual({
      filters: { q: "west", view: "assigned", sortBy: "name", sortDir: "desc", criteria: { field: "f1" } },
      columns: ["name", "depth"],
      timeZone: Intl.DateTimeFormat().resolvedOptions().timeZone,
    });

    await user.click(screen.getByRole("link", { name: "Leave" }));
    expect(screen.getByText("Another page")).toBeInTheDocument();
    expect(screen.getByText("Exporting moorings…")).toBeInTheDocument();
    // The browser asks before the person closes the tab.
    const closing = new Event("beforeunload", { cancelable: true });
    window.dispatchEvent(closing);
    expect(closing.defaultPrevented).toBe(true);

    held.answer();
    expect(await screen.findByText("Exported moorings. The file is in your downloads.")).toBeInTheDocument();
    expect(screen.queryByText("Exporting moorings…")).not.toBeInTheDocument();
    expect(saved.map((f) => f.name)).toEqual(["ptown-moorings.csv"]);
    const after = new Event("beforeunload", { cancelable: true });
    window.dispatchEvent(after);
    expect(after.defaultPrevented).toBe(false);
  });

  it("does not start the same export two times", async () => {
    const held = heldServer();
    const { user } = renderPage();
    await exportFrom(user);
    await waitFor(() => expect(held.bodies).toHaveLength(1));
    await exportFrom(user);
    expect(screen.getAllByText("Exporting moorings…")).toHaveLength(1);
    held.answer();
    await waitFor(() => expect(saved).toHaveLength(1));
    expect(held.bodies).toHaveLength(1);
  });

  it("shows the reason of a refusal, and offers Retry", async () => {
    const held = heldServer();
    const { user } = renderPage();
    await exportFrom(user);
    await waitFor(() => expect(held.bodies).toHaveLength(1));
    held.answer(HttpResponse.json({ message: "Unknown export column." }, { status: 400 }));
    expect(await screen.findByText("Unknown export column.")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByText("Exporting moorings…")).toBeInTheDocument();
    await waitFor(() => expect(held.bodies).toHaveLength(2));
    held.answer(HttpResponse.error() as Response);
    expect(await screen.findByText(/did not finish. Check your connection/)).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Dismiss the export of moorings" }));
    expect(screen.queryByText("Could not export moorings")).not.toBeInTheDocument();
    expect(saved).toEqual([]);
  });

  it("exports the selected rows", async () => {
    const held = heldServer();
    const { user } = renderPage(<Page exportCsv={{ recordIds: (ids) => ids.map((id) => `rec-${id}`) }} />);
    await user.click(await screen.findByRole("checkbox", { name: /Bravo/ }));
    await user.click(screen.getByRole("button", { name: "Export selected" }));
    const dialog = screen.getByRole("dialog", { name: "Export moorings" });
    expect(dialog).toHaveTextContent("The file holds the 1 selected mooring.");
    await user.click(within(dialog).getByRole("button", { name: "Export" }));
    await waitFor(() => expect(held.bodies).toHaveLength(1));
    expect(held.bodies[0]).toMatchObject({ selectedIds: ["rec-r2"], filters: { sortBy: "name", sortDir: "desc" } });
    held.answer();
    await waitFor(() => expect(saved).toHaveLength(1));
  });

  it("needs one row and one column", async () => {
    const { user } = renderPage();
    await user.click(await screen.findByRole("button", { name: "Export" }));
    const dialog = screen.getByRole("dialog", { name: "Export moorings" });
    await user.click(within(dialog).getByRole("checkbox", { name: "Name" }));
    expect(within(dialog).getByRole("button", { name: "Export" })).toBeDisabled();
  });

  it("is off for an empty list", async () => {
    renderPage(<Page total={0} />);
    expect(await screen.findByRole("button", { name: "Export" })).toBeDisabled();
  });
});
