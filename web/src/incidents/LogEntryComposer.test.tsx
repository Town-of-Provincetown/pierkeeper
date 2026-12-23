import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { http, HttpResponse } from "msw";
import { fireEvent, within } from "@testing-library/react";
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

describe("Show where files can go", () => {
  it("offers the drop area before a person writes, and lights it while files are over the page", async () => {
    await mount();
    expect(screen.getByRole("button", { name: /Drag photos or files here, or choose files/ })).toBeInTheDocument();
    fireEvent.dragOver(document.body, { dataTransfer: transfer([fileOf("a.jpg", "image/jpeg")]) });
    expect(screen.getByRole("button", { name: /^Drop files here/ })).toBeInTheDocument();
    fireEvent.dragLeave(document.body, { dataTransfer: transfer([]) });
    expect(screen.queryByRole("button", { name: /^Drop files here/ })).not.toBeInTheDocument();
  });
});

describe("Draw on a photo", () => {
  const getContext = HTMLCanvasElement.prototype.getContext;
  const toBlob = HTMLCanvasElement.prototype.toBlob;
  beforeEach(() => {
    HTMLCanvasElement.prototype.getContext = vi.fn(() => null) as unknown as typeof getContext;
    HTMLCanvasElement.prototype.toBlob = vi.fn((cb: BlobCallback) => cb(new Blob(["drawn"], { type: "image/png" })));
  });
  afterEach(() => {
    HTMLCanvasElement.prototype.getContext = getContext;
    HTMLCanvasElement.prototype.toBlob = toBlob;
  });

  async function drawLine() {
    const canvas = await screen.findByLabelText("Drawing canvas");
    fireEvent.pointerDown(canvas, { pointerId: 1, pointerType: "mouse", button: 0, clientX: 20, clientY: 20 });
    fireEvent.pointerMove(canvas, { pointerId: 1, pointerType: "mouse", clientX: 60, clientY: 60 });
    fireEvent.pointerUp(canvas, { pointerId: 1, pointerType: "mouse" });
    await userEvent.click(screen.getByRole("button", { name: "Done" }));
  }

  it("sends the original and the marked copy, and offers no drawing on other files", async () => {
    let names: string[] = [];
    server.use(http.post(`${API}/admin/log-entries/with-evidence`, async ({ request }) => {
      names = [...(await request.text()).matchAll(/name="files"; filename="([^"]+)"/g)].map((m) => m[1]);
      return HttpResponse.json({ id: "e1" }, { status: 201 });
    }));
    const { note, onCreated } = await mount();
    fireEvent.drop(note, { dataTransfer: transfer([new File(["a"], "dock.jpg", { type: "image/jpeg" }), new File(["b"], "Report.pdf", { type: "application/pdf" })]) });
    expect(screen.getAllByRole("button", { name: /^Draw on it/ })).toHaveLength(1);
    await userEvent.click(screen.getByRole("button", { name: "Draw on it : dock.jpg" }));
    await drawLine();
    expect(screen.getByText("With your drawing. The original is kept too.")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Log it" }));
    await waitFor(() => expect(onCreated).toHaveBeenCalled());
    expect(names).toEqual(["dock.jpg", "dock (marked).png", "Report.pdf"]);
  });

  it("takes the marked copy away when the person clears the drawing", async () => {
    const { note } = await mount();
    fireEvent.drop(note, { dataTransfer: transfer([new File(["a"], "dock.jpg", { type: "image/jpeg" })]) });
    await userEvent.click(screen.getByRole("button", { name: /^Draw on it/ }));
    await drawLine();
    await userEvent.click(screen.getByRole("button", { name: /^Edit drawing/ }));
    await userEvent.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Clear" }));
    await userEvent.click(screen.getByRole("button", { name: "Done" }));
    expect(screen.queryByText("With your drawing. The original is kept too.")).not.toBeInTheDocument();
  });

  it("counts the marked copy in the 10 files", async () => {
    const { note } = await mount();
    fireEvent.drop(note, { dataTransfer: transfer(Array.from({ length: 10 }, (_, i) => fileOf(`p${i}.jpg`, "image/jpeg"))) });
    await userEvent.click(screen.getByRole("button", { name: "Draw on it : p0.jpg" }));
    await drawLine();
    expect(screen.getByText("One entry can hold 10 files, and a drawing adds one. Remove a file first.")).toBeInTheDocument();
  });
});
