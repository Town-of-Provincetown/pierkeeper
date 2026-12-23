import { describe, expect, it, vi } from "vitest";
import { http, HttpResponse } from "msw";
import { fireEvent } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { renderWithProviders, screen, waitFor } from "../test/renderWithProviders";
import { server } from "../test/server";
import { LogEntryComposer } from "./LogEntryComposer";

const API = "*/api/v1";

function fileOf(name: string, type: string, size = 10) {
  const f = new File(["x"], name, { type });
  Object.defineProperty(f, "size", { value: size });
  return f;
}

function transfer(files: File[], folders: string[] = []) {
  return {
    types: ["Files"],
    files,
    items: files.map((f) => ({ kind: "file", webkitGetAsEntry: () => ({ isDirectory: folders.includes(f.name) }) })),
    dropEffect: "none",
  };
}

async function mount() {
  const onCreated = vi.fn();
  renderWithProviders(<LogEntryComposer onCreated={onCreated} />);
  const note = await screen.findByLabelText("Note");
  return { note, onCreated };
}

describe("Drop files on the entry box", () => {
  it("marks the box while files are over it, adds files of any type and sends them", async () => {
    let names: string[] = [];
    server.use(http.post(`${API}/admin/log-entries/with-evidence`, async ({ request }) => {
      const body = await request.text();
      names = [...body.matchAll(/name="files"; filename="([^"]+)"/g)].map((m) => m[1]);
      return HttpResponse.json({ id: "e1" }, { status: 201 });
    }));
    const { note, onCreated } = await mount();
    const files = [new File(["a"], "dock.jpg", { type: "image/jpeg" }), new File(["b"], "Report.docx", { type: "" }), new File(["c"], "clip.mp4", { type: "video/mp4" })];
    fireEvent.dragEnter(note, { dataTransfer: transfer(files) });
    expect(screen.getByText("Drop files to add them to the entry")).toBeInTheDocument();
    fireEvent.drop(note, { dataTransfer: transfer(files) });
    expect(screen.queryByText("Drop files to add them to the entry")).not.toBeInTheDocument();
    expect(screen.getByRole("list", { name: "Chosen files" })).toHaveTextContent("dock.jpg");
    expect(screen.getByRole("button", { name: "Remove Report.docx" })).toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: "Log it" }));
    await waitFor(() => expect(onCreated).toHaveBeenCalled());
    expect(names).toEqual(["dock.jpg", "Report.docx", "clip.mp4"]);
  });

  it("refuses a file over 100 MB, an empty file and a folder, and keeps the good file", async () => {
    const { note } = await mount();
    const MB = 1024 * 1024;
    fireEvent.drop(note, {
      dataTransfer: transfer([fileOf("exact.zip", "", 100 * MB), fileOf("huge.zip", "", 100 * MB + 1), fileOf("none.txt", "", 0), fileOf("Photos", "")], ["Photos"]),
    });
    expect(screen.getByText("huge.zip is larger than 100 MB. none.txt is empty. A folder cannot be added. Drop the files in it.")).toBeInTheDocument();
    expect(screen.getAllByRole("button", { name: /^Remove / })).toHaveLength(1);
    expect(screen.getByRole("button", { name: "Remove exact.zip" })).toBeInTheDocument();
  });

  it("keeps 10 files at most and says so", async () => {
    const { note } = await mount();
    fireEvent.drop(note, { dataTransfer: transfer(Array.from({ length: 12 }, (_, i) => fileOf(`f${i}.txt`, "text/plain"))) });
    expect(screen.getAllByRole("button", { name: /^Remove / })).toHaveLength(10);
    expect(screen.getByText("One entry can hold 10 files. The other files were not added.")).toBeInTheDocument();
  });

  it("leaves text that a person drags into the note alone", async () => {
    const { note } = await mount();
    fireEvent.dragEnter(note, { dataTransfer: { types: ["text/plain"], files: [], items: [] } });
    expect(screen.queryByText("Drop files to add them to the entry")).not.toBeInTheDocument();
    expect(fireEvent.drop(note, { dataTransfer: { types: ["text/plain"], files: [], items: [] } })).toBe(true);
  });
});
