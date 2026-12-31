import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { useRef, useState, type ReactNode } from "react";
import { act, fireEvent } from "@testing-library/react";
import { useBottomSheetObstacle, useCornerObstacle } from "../lib/cornerInset";
import { http, HttpResponse } from "msw";
import { Routes, Route } from "react-router";
import { renderWithProviders, screen, waitFor, within } from "../test/renderWithProviders";
import { server, loggedOutMeHandler } from "../test/server";
import { currentBasePath } from "../tenant/context";
import { AppLayout } from "../nav/AppLayout";

// The real capture needs a browser (e2e/console-v2/f9-feedback-screenshot.spec.ts). Most tests here
// run without a picture, as when the capture fails.
const capturePage = vi.hoisted(() => vi.fn<() => Promise<File>>());
vi.mock("./capturePage", () => ({ capturePage }));
beforeEach(() => {
  capturePage.mockReset();
  capturePage.mockRejectedValue(new Error("no picture"));
  vi.spyOn(console, "error").mockImplementation(() => {});
});
afterEach(() => {
  vi.mocked(console.error).mockRestore();
});

const API = `${window.location.origin}${currentBasePath()}/api/v1`;

// A stand-in for the depth legend: a box whose top is 160 px above the bottom of the window.
function Legend() {
  const ref = useRef<HTMLDivElement>(null);
  useCornerObstacle(ref);
  return <div ref={ref} data-testid="legend" />;
}

function LegendPage() {
  const [shown, setShown] = useState(true);
  return <>
    <h1>Legend page</h1>
    <button type="button" onClick={() => setShown(false)}>Hide the legend</button>
    {shown && <Legend />}
  </>;
}

function Sheet() {
  const ref = useRef<HTMLDivElement>(null);
  useBottomSheetObstacle(ref);
  return <div ref={ref} data-testid="sheet" />;
}

function SheetPage() {
  const [shown, setShown] = useState(true);
  return <>
    <h1>Sheet page</h1>
    <button type="button" onClick={() => setShown(false)}>Close sheet</button>
    {shown && <Sheet />}
  </>;
}

function DepthBar() {
  const ref = useRef<HTMLDivElement>(null);
  useBottomSheetObstacle(ref);
  return <div ref={ref} data-testid="depth-bar" />;
}

function MultiObstaclePage() {
  const [sheetShown, setSheetShown] = useState(true);
  const [depthShown, setDepthShown] = useState(true);
  return <>
    <h1>Multi obstacle page</h1>
    <button type="button" onClick={() => setSheetShown(false)}>Close sheet</button>
    <button type="button" onClick={() => setDepthShown(false)}>Hide depth bar</button>
    {depthShown && <DepthBar />}
    {sheetShown && <Sheet />}
  </>;
}

function BackgroundLegend() {
  const ref = useRef<HTMLDivElement>(null);
  useCornerObstacle(ref);
  return <div ref={ref} data-testid="bg-legend" />;
}

function OuterSheet() {
  const ref = useRef<HTMLDivElement>(null);
  useBottomSheetObstacle(ref);
  return <div ref={ref} data-testid="outer-sheet" />;
}

function ConsoleEmbeddedMapPage() {
  return <>
    <h1>Embedded harbor map</h1>
    <Legend />
    <DepthBar />
  </>;
}

function app(route = "/", outer?: ReactNode) {
  return renderWithProviders(
    <>
      {outer}
      <Routes>
        <Route element={<AppLayout />}>
          <Route path="/" element={<h1>Map page</h1>} />
          <Route path="/legend" element={<LegendPage />} />
          <Route path="/sheet" element={<SheetPage />} />
          <Route path="/multi-sheet" element={<MultiObstaclePage />} />
          <Route path="/console/embedded-map" element={<ConsoleEmbeddedMapPage />} />
        </Route>
      </Routes>
    </>,
    { route },
  );
}

// The feedback button (#25): a signed-in person sends a problem or an idea from any page.
describe("FeedbackButton", () => {
  it("does not show to a person who is not signed in", async () => {
    server.use(loggedOutMeHandler);
    app();
    await screen.findByRole("heading", { name: "Map page" });
    await waitFor(() => expect(screen.queryByRole("button", { name: "Feedback" })).toBeNull());
  });

  it("sends an idea with the page and the window, then thanks the person", async () => {
    let body: Record<string, unknown> | null = null;
    server.use(http.post(`${API}/feedback`, async ({ request }) => {
      body = (await request.json()) as Record<string, unknown>;
      return new HttpResponse(null, { status: 204 });
    }));
    const { user } = app();
    await user.click(await screen.findByRole("button", { name: "Feedback" }));
    const dialog = screen.getByRole("dialog", { name: "Send feedback" });
    expect(document.querySelectorAll("form form")).toHaveLength(0);

    // An empty message stays in the form with the error under the field.
    await user.click(within(dialog).getByRole("button", { name: "Send" }));
    expect(within(dialog).getByText("Write your message.")).toBeTruthy();
    expect(body).toBeNull();

    await user.click(within(dialog).getByRole("radio", { name: "An idea" }));
    await user.type(within(dialog).getByLabelText("Your message"), "Show the tide.");
    await user.click(within(dialog).getByRole("button", { name: "Send" }));

    expect(await screen.findByText("Thank you. We got your message.")).toBeTruthy();
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(body).toMatchObject({ kind: "idea", message: "Show the tide.", pageUrl: window.location.href });
    expect(typeof body!.screenWidth).toBe("number");
    expect(typeof body!.browser).toBe("string");
    const feedbackBtn = screen.getByRole("button", { name: "Feedback" });
    expect(feedbackBtn).toBeTruthy();
    expect(feedbackBtn).toHaveAttribute("data-feedback-button", "true");
  });

  it("keeps the message when the server refuses the 101st in one hour", async () => {
    server.use(http.post(`${API}/feedback`, () =>
      HttpResponse.json({ message: "You sent 100 messages in the last hour. Send this message later." }, { status: 429 })));
    const { user } = app();
    await user.click(await screen.findByRole("button", { name: "Feedback" }));
    const dialog = screen.getByRole("dialog", { name: "Send feedback" });
    await user.type(within(dialog).getByLabelText("Your message"), "The map is blank.");
    await user.click(within(dialog).getByRole("button", { name: "Send" }));
    expect(await screen.findByText("You sent 100 messages in the last hour. Send this message later.")).toBeTruthy();
    expect(screen.getByRole("dialog", { name: "Send feedback" })).toBeTruthy();
    expect((within(dialog).getByLabelText("Your message") as HTMLTextAreaElement).value).toBe("The map is blank.");
  });

  it("shows the server's field error under the message", async () => {
    server.use(http.post(`${API}/feedback`, () =>
      HttpResponse.json({ message: "Write at most 5000 characters.", field: "message" }, { status: 400 })));
    const { user } = app();
    await user.click(await screen.findByRole("button", { name: "Feedback" }));
    const dialog = screen.getByRole("dialog", { name: "Send feedback" });
    await user.type(within(dialog).getByLabelText("Your message"), "x");
    await user.click(within(dialog).getByRole("button", { name: "Send" }));
    expect(await within(dialog).findByText("Write at most 5000 characters.")).toBeTruthy();
  });

  it("moves above a map legend in the corner, and back when the legend goes", async () => {
    const rect = HTMLElement.prototype.getBoundingClientRect;
    HTMLElement.prototype.getBoundingClientRect = function () {
      if (this.getAttribute("data-testid") === "legend") {
        return { top: window.innerHeight - 160, bottom: window.innerHeight - 24, left: 0, right: 0, width: 0, height: 136, x: 0, y: 0, toJSON: () => ({}) } as DOMRect;
      }
      return rect.call(this);
    };
    try {
      const { user } = app("/legend");
      const button = await screen.findByRole("button", { name: "Feedback" });
      await waitFor(() => expect(button.style.getPropertyValue("--corner-inset")).toBe("160px"));
      expect(button.className).toContain("md:bottom-[max(3rem,calc(var(--corner-inset,0px)+0.75rem))]");
      await user.click(screen.getByRole("button", { name: "Hide the legend" }));
      await waitFor(() => expect(screen.getByRole("button", { name: "Feedback" }).style.getPropertyValue("--corner-inset")).toBe(""));
    } finally {
      HTMLElement.prototype.getBoundingClientRect = rect;
    }
  });

  it("moves above an open bottom sheet on a narrow screen and ignores it on a wide screen", async () => {
    const rect = HTMLElement.prototype.getBoundingClientRect;
    const origWidth = window.innerWidth;
    HTMLElement.prototype.getBoundingClientRect = function () {
      if (this.getAttribute("data-testid") === "sheet") {
        return { top: window.innerHeight - 280, bottom: window.innerHeight - 12, left: 12, right: 378, width: 366, height: 268, x: 12, y: window.innerHeight - 280, toJSON: () => ({}) } as DOMRect;
      }
      return rect.call(this);
    };
    try {
      Object.defineProperty(window, "innerWidth", { value: 390, configurable: true, writable: true });
      const { user } = app("/sheet");
      const button = await screen.findByRole("button", { name: "Feedback" });
      await waitFor(() => expect(button.style.getPropertyValue("--sheet-inset")).toBe("280px"));
      expect(button.className).toContain("bottom-[max(3rem,calc(var(--sheet-inset,0px)+0.75rem))]");

      Object.defineProperty(window, "innerWidth", { value: 1440, configurable: true, writable: true });
      act(() => {
        window.dispatchEvent(new Event("resize"));
      });
      await waitFor(() => expect(screen.getByRole("button", { name: "Feedback" }).style.getPropertyValue("--sheet-inset")).toBe(""));

      Object.defineProperty(window, "innerWidth", { value: 390, configurable: true, writable: true });
      act(() => {
        window.dispatchEvent(new Event("resize"));
      });
      await waitFor(() => expect(screen.getByRole("button", { name: "Feedback" }).style.getPropertyValue("--sheet-inset")).toBe("280px"));

      await user.click(screen.getByRole("button", { name: "Close sheet" }));
      await waitFor(() => expect(screen.getByRole("button", { name: "Feedback" }).style.getPropertyValue("--sheet-inset")).toBe(""));
    } finally {
      Object.defineProperty(window, "innerWidth", { value: origWidth, configurable: true, writable: true });
      HTMLElement.prototype.getBoundingClientRect = rect;
    }
  });

  it("keeps the highest narrow-screen obstacle inset when one of multiple obstacles unmounts", async () => {
    const rect = HTMLElement.prototype.getBoundingClientRect;
    const origWidth = window.innerWidth;
    HTMLElement.prototype.getBoundingClientRect = function () {
      if (this.getAttribute("data-testid") === "sheet") {
        return { top: window.innerHeight - 280, bottom: window.innerHeight - 12, left: 12, right: 378, width: 366, height: 268, x: 12, y: window.innerHeight - 280, toJSON: () => ({}) } as DOMRect;
      }
      if (this.getAttribute("data-testid") === "depth-bar") {
        return { top: window.innerHeight - 60, bottom: window.innerHeight - 24, left: 12, right: 344, width: 332, height: 36, x: 12, y: window.innerHeight - 60, toJSON: () => ({}) } as DOMRect;
      }
      return rect.call(this);
    };
    try {
      Object.defineProperty(window, "innerWidth", { value: 390, configurable: true, writable: true });
      const { user } = app("/multi-sheet");
      const button = await screen.findByRole("button", { name: "Feedback" });
      await waitFor(() => expect(button.style.getPropertyValue("--sheet-inset")).toBe("280px"));

      await user.click(screen.getByRole("button", { name: "Close sheet" }));
      await waitFor(() => expect(screen.getByRole("button", { name: "Feedback" }).style.getPropertyValue("--sheet-inset")).toBe("60px"));

      await user.click(screen.getByRole("button", { name: "Hide depth bar" }));
      await waitFor(() => expect(screen.getByRole("button", { name: "Feedback" }).style.getPropertyValue("--sheet-inset")).toBe(""));
    } finally {
      Object.defineProperty(window, "innerWidth", { value: origWidth, configurable: true, writable: true });
      HTMLElement.prototype.getBoundingClientRect = rect;
    }
  });

  it("ignores hidden zero-rect obstacles and narrow bottom-left obstacles that clear the Feedback button horizontally", async () => {
    const rect = HTMLElement.prototype.getBoundingClientRect;
    const origWidth = window.innerWidth;
    let hidden = true;
    HTMLElement.prototype.getBoundingClientRect = function () {
      if (this.getAttribute("data-testid") === "legend") {
        return { top: 0, bottom: 0, left: 0, right: 0, width: 0, height: 0, x: 0, y: 0, toJSON: () => ({}) } as DOMRect;
      }
      if (this.getAttribute("data-testid") === "depth-bar") {
        if (hidden) {
          return { top: 0, bottom: 0, left: 0, right: 0, width: 0, height: 0, x: 0, y: 0, toJSON: () => ({}) } as DOMRect;
        }
        // Narrow bottom-left .depth-readout at 390 px: max-width calc(100vw - 12rem) = 198 px -> right 210 px.
        return { top: window.innerHeight - 92, bottom: window.innerHeight - 24, left: 12, right: 210, width: 198, height: 68, x: 12, y: window.innerHeight - 92, toJSON: () => ({}) } as DOMRect;
      }
      if (this.getAttribute("data-testid") === "sheet") {
        return { top: 0, bottom: 0, left: 0, right: 0, width: 0, height: 0, x: 0, y: 0, toJSON: () => ({}) } as DOMRect;
      }
      return rect.call(this);
    };
    try {
      Object.defineProperty(window, "innerWidth", { value: 390, configurable: true, writable: true });

      const legendView = app("/legend");
      const legendBtn = await screen.findByRole("button", { name: "Feedback" });
      expect(legendBtn.style.getPropertyValue("--corner-inset")).toBe("");
      legendView.unmount();

      const multiView = app("/multi-sheet");
      const button = await screen.findByRole("button", { name: "Feedback" });
      // Hidden display:none obstacles (0x0 rect) must never report window.innerHeight as --sheet-inset.
      expect(button.style.getPropertyValue("--sheet-inset")).toBe("");

      // Wrapped bottom-left depth readout (right: 210 on 390 px) clears Feedback horizontally.
      hidden = false;
      act(() => {
        window.dispatchEvent(new Event("resize"));
      });
      expect(button.style.getPropertyValue("--sheet-inset")).toBe("");
      multiView.unmount();
    } finally {
      Object.defineProperty(window, "innerWidth", { value: origWidth, configurable: true, writable: true });
      HTMLElement.prototype.getBoundingClientRect = rect;
    }
  });

  it("ignores corner obstacles inside the Console panel while measuring background chart legends", async () => {
    const rect = HTMLElement.prototype.getBoundingClientRect;
    const origWidth = window.innerWidth;
    const origHeight = window.innerHeight;
    HTMLElement.prototype.getBoundingClientRect = function () {
      if (this.getAttribute("data-testid") === "legend") {
        // The embedded FullDepthLegend sits inside the upper half of the Console panel on /console/harbor.
        return { top: 300, bottom: 425, left: 867, right: 1091, width: 224, height: 125, x: 867, y: 300, toJSON: () => ({}) } as DOMRect;
      }
      if (this.getAttribute("data-testid") === "bg-legend") {
        // The legend of the background chart sits in the lower right corner of the window.
        return { top: 751, bottom: 876, left: 1160, right: 1384, width: 224, height: 125, x: 1160, y: 751, toJSON: () => ({}) } as DOMRect;
      }
      return rect.call(this);
    };
    try {
      Object.defineProperty(window, "innerWidth", { value: 1440, configurable: true, writable: true });
      Object.defineProperty(window, "innerHeight", { value: 900, configurable: true, writable: true });

      const panelOnly = app("/console/embedded-map");
      const panelOnlyBtn = await screen.findByRole("button", { name: "Feedback" });
      await screen.findByRole("heading", { name: "Embedded harbor map" });
      expect(screen.getByTestId("legend").closest('[data-console-panel="true"]')).not.toBeNull();
      expect(panelOnlyBtn.style.getPropertyValue("--corner-inset")).toBe("");
      panelOnly.unmount();

      const withBgLegend = app("/console/embedded-map", <BackgroundLegend />);
      const withBgBtn = await screen.findByRole("button", { name: "Feedback" });
      await screen.findByRole("heading", { name: "Embedded harbor map" });
      expect(screen.getByTestId("legend").closest('[data-console-panel="true"]')).not.toBeNull();
      expect(screen.getByTestId("bg-legend").closest('[data-console-panel="true"]')).toBeNull();
      await waitFor(() => expect(withBgBtn.style.getPropertyValue("--corner-inset")).toBe("149px"));
      withBgLegend.unmount();
    } finally {
      Object.defineProperty(window, "innerWidth", { value: origWidth, configurable: true, writable: true });
      Object.defineProperty(window, "innerHeight", { value: origHeight, configurable: true, writable: true });
      HTMLElement.prototype.getBoundingClientRect = rect;
    }
  });

  it("ignores bottom-sheet obstacles inside the Console panel while measuring bottom sheets outside it", async () => {
    const rect = HTMLElement.prototype.getBoundingClientRect;
    const origWidth = window.innerWidth;
    const origHeight = window.innerHeight;
    HTMLElement.prototype.getBoundingClientRect = function () {
      if (this.getAttribute("data-testid") === "depth-bar") {
        // The embedded FullDepthReadout sits inside the upper half of the Console panel on a narrow window.
        return { top: 392, bottom: 424, left: 21, right: 315, width: 294, height: 32, x: 21, y: 392, toJSON: () => ({}) } as DOMRect;
      }
      if (this.getAttribute("data-testid") === "outer-sheet") {
        // A wide bottom sheet outside the Console panel lifts the Feedback button above its top edge.
        return { top: 442, bottom: 832, left: 12, right: 378, width: 366, height: 390, x: 12, y: 442, toJSON: () => ({}) } as DOMRect;
      }
      return rect.call(this);
    };
    try {
      Object.defineProperty(window, "innerWidth", { value: 390, configurable: true, writable: true });
      Object.defineProperty(window, "innerHeight", { value: 844, configurable: true, writable: true });

      const panelOnly = app("/console/embedded-map");
      const panelOnlyBtn = await screen.findByRole("button", { name: "Feedback" });
      await screen.findByRole("heading", { name: "Embedded harbor map" });
      expect(screen.getByTestId("depth-bar").closest('[data-console-panel="true"]')).not.toBeNull();
      expect(panelOnlyBtn.style.getPropertyValue("--sheet-inset")).toBe("");
      panelOnly.unmount();

      const withOuterSheet = app("/console/embedded-map", <OuterSheet />);
      const withOuterBtn = await screen.findByRole("button", { name: "Feedback" });
      await screen.findByRole("heading", { name: "Embedded harbor map" });
      expect(screen.getByTestId("depth-bar").closest('[data-console-panel="true"]')).not.toBeNull();
      expect(screen.getByTestId("outer-sheet").closest('[data-console-panel="true"]')).toBeNull();
      await waitFor(() => expect(withOuterBtn.style.getPropertyValue("--sheet-inset")).toBe("402px"));
      withOuterSheet.unmount();
    } finally {
      Object.defineProperty(window, "innerWidth", { value: origWidth, configurable: true, writable: true });
      Object.defineProperty(window, "innerHeight", { value: origHeight, configurable: true, writable: true });
      HTMLElement.prototype.getBoundingClientRect = rect;
    }
  });
});

function makePngFile(name = "shot.png", sizeBytes = 32): File {
  const bytes = new Uint8Array(sizeBytes);
  bytes.set([0x89, 0x50, 0x4e, 0x47], 0);
  return new File([bytes], name, { type: "image/png" });
}

function dispatchPaste(files: File[]) {
  const event = new Event("paste", { bubbles: true, cancelable: true }) as unknown as ClipboardEvent;
  const items = files.map((file) => ({
    kind: "file",
    type: file.type,
    getAsFile: () => file,
  }));
  Object.defineProperty(event, "clipboardData", {
    value: {
      items,
      files,
    },
  });
  act(() => {
    window.dispatchEvent(event);
  });
}

describe("FeedbackButton images and annotator", () => {
  const ctxCalls: string[] = [];
  const origGetContext = HTMLCanvasElement.prototype.getContext;
  const origToBlob = HTMLCanvasElement.prototype.toBlob;

  beforeEach(() => {
    ctxCalls.length = 0;
    const mockCtx = {
      clearRect: () => ctxCalls.push("clearRect"),
      drawImage: () => ctxCalls.push("drawImage"),
      fillRect: () => ctxCalls.push("fillRect"),
      strokeRect: () => ctxCalls.push("strokeRect"),
      beginPath: () => ctxCalls.push("beginPath"),
      moveTo: () => ctxCalls.push("moveTo"),
      lineTo: () => ctxCalls.push("lineTo"),
      arc: () => ctxCalls.push("arc"),
      fill: () => ctxCalls.push("fill"),
      stroke: () => ctxCalls.push("stroke"),
      save: () => {},
      restore: () => {},
      strokeStyle: "",
      fillStyle: "",
      lineWidth: 1,
      lineCap: "butt",
      lineJoin: "miter",
    } as unknown as CanvasRenderingContext2D;
    HTMLCanvasElement.prototype.getContext = vi.fn(() => mockCtx) as unknown as typeof origGetContext;
    HTMLCanvasElement.prototype.toBlob = vi.fn((cb: BlobCallback) => {
      cb(new Blob(["flattened-png"], { type: "image/png" }));
    });
  });

  afterEach(() => {
    HTMLCanvasElement.prototype.getContext = origGetContext;
    HTMLCanvasElement.prototype.toBlob = origToBlob;
  });

  it("pastes a screenshot, draws with tools, reopens to edit, and submits multipart feedback", async () => {
    // jsdom files do not survive formData() parsing here (tracker.test.tsx), so read the raw body.
    let contentType = "";
    let raw: string | null = null;
    server.use(http.post(`${API}/feedback`, async ({ request }) => {
      contentType = request.headers.get("content-type") ?? "";
      raw = await request.text();
      return new HttpResponse(null, { status: 204 });
    }));

    const { user } = app();
    await user.click(await screen.findByRole("button", { name: "Feedback" }));
    const dialog = screen.getByRole("dialog", { name: "Send feedback" });

    // Pasting plain text with no files leaves normal paste alone.
    dispatchPaste([]);
    expect(within(dialog).queryByRole("heading", { name: "Annotate image" })).toBeNull();

    // Pasting a PNG attaches it and opens the drawing tool immediately.
    dispatchPaste([makePngFile("image.png")]);
    expect(await within(dialog).findByRole("heading", { name: "Annotate image" })).toBeTruthy();
    expect(document.querySelectorAll("form form")).toHaveLength(0);

    const canvas = within(dialog).getByLabelText("Drawing canvas");
    canvas.getBoundingClientRect = () => ({
      left: 0, top: 0, width: 400, height: 300, right: 400, bottom: 300, x: 0, y: 0, toJSON: () => ({}),
    } as DOMRect);

    // Draw with Pen, Arrow, and Rectangle using different colors and thickness.
    fireEvent.pointerDown(canvas, { pointerId: 1, pointerType: "mouse", button: 0, clientX: 20, clientY: 20 });
    fireEvent.pointerMove(canvas, { pointerId: 1, pointerType: "mouse", clientX: 60, clientY: 60 });
    fireEvent.pointerUp(canvas, { pointerId: 1, pointerType: "mouse" });

    await user.click(within(dialog).getByRole("button", { name: "Arrow" }));
    await user.click(within(dialog).getByRole("button", { name: "Blue" }));
    await user.click(within(dialog).getByRole("button", { name: "Thick" }));
    fireEvent.pointerDown(canvas, { pointerId: 2, pointerType: "touch", clientX: 30, clientY: 30 });
    fireEvent.pointerMove(canvas, { pointerId: 2, pointerType: "touch", clientX: 120, clientY: 90 });
    fireEvent.pointerUp(canvas, { pointerId: 2, pointerType: "touch" });

    await user.click(within(dialog).getByRole("button", { name: "Rectangle" }));
    fireEvent.pointerDown(canvas, { pointerId: 3, pointerType: "mouse", button: 0, clientX: 50, clientY: 50 });
    fireEvent.pointerMove(canvas, { pointerId: 3, pointerType: "mouse", clientX: 150, clientY: 140 });
    fireEvent.pointerUp(canvas, { pointerId: 3, pointerType: "mouse" });

    expect(ctxCalls).toContain("stroke");
    expect(ctxCalls).toContain("strokeRect");

    // Undo removes the last stroke, Clear removes all, and drawing one more enables Done.
    const undoBtn = within(dialog).getByRole("button", { name: "Undo" }) as HTMLButtonElement;
    const clearBtn = within(dialog).getByRole("button", { name: "Clear" }) as HTMLButtonElement;
    expect(undoBtn.disabled).toBe(false);
    await user.click(undoBtn);
    await user.click(clearBtn);
    expect(undoBtn.disabled).toBe(true);
    expect(clearBtn.disabled).toBe(true);

    await user.click(within(dialog).getByRole("button", { name: "Pen" }));
    fireEvent.pointerDown(canvas, { pointerId: 4, pointerType: "mouse", button: 0, clientX: 40, clientY: 40 });
    fireEvent.pointerUp(canvas, { pointerId: 4, pointerType: "mouse" });
    await user.click(within(dialog).getByRole("button", { name: "Done" }));

    // Back in the form: thumbnail is visible and Edit reopens with existing stroke.
    expect(await within(dialog).findByRole("heading", { name: "Send feedback" })).toBeTruthy();
    const list = within(dialog).getByRole("list", { name: "Attached images" });
    expect(within(list).getByAltText("screenshot-1.png")).toBeTruthy();

    await user.click(within(list).getByRole("button", { name: /Edit screenshot-1\.png/ }));
    expect(await within(dialog).findByRole("heading", { name: "Annotate image" })).toBeTruthy();
    expect((within(dialog).getByRole("button", { name: "Undo" }) as HTMLButtonElement).disabled).toBe(false);
    await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(await within(dialog).findByRole("heading", { name: "Send feedback" })).toBeTruthy();

    await user.type(within(dialog).getByLabelText("Your message"), "See the arrow on the button.");
    await user.click(within(dialog).getByRole("button", { name: "Send" }));

    expect(await screen.findByText("Thank you. We got your message.")).toBeTruthy();
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(contentType).toContain("multipart/form-data");
    expect(raw).not.toBeNull();
    const body = raw as unknown as string;
    expect(body).toMatch(/name="kind"\r\n\r\nproblem/);
    expect(body).toMatch(/name="message"\r\n\r\nSee the arrow on the button\./);
    expect(body.match(/name="images"; filename="[^"]+"\r\nContent-Type: image\/png/g)).toHaveLength(1);
    // The drawing was flattened through the canvas export (jsdom does not serialize blob bytes).
    expect(HTMLCanvasElement.prototype.toBlob).toHaveBeenCalled();
  });

  it("validates image types, sizes, and count, and supports file picker add and remove", async () => {
    const { user } = app();
    await user.click(await screen.findByRole("button", { name: "Feedback" }));
    const dialog = screen.getByRole("dialog", { name: "Send feedback" });
    const fileInput = within(dialog).getByLabelText("Add image") as HTMLInputElement;

    // Non-PNG/JPEG and >10 MB files show inline errors without attaching.
    const gif = new File(["GIF89a"], "anim.gif", { type: "image/gif" });
    fireEvent.change(fileInput, { target: { files: [gif] } });
    expect(within(dialog).getByText("Attach PNG or JPEG images only.")).toBeTruthy();

    const oversized = makePngFile("huge.png", 10 * 1024 * 1024 + 1);
    fireEvent.change(fileInput, { target: { files: [oversized] } });
    expect(within(dialog).getByText("huge.png is larger than 10 MB.")).toBeTruthy();

    // Selecting 1 valid JPEG opens the annotator; Done returns to the list.
    const jpg = new File([new Uint8Array([0xff, 0xd8, 0xff])], "dock.jpg", { type: "image/jpeg" });
    fireEvent.change(fileInput, { target: { files: [jpg] } });
    expect(await within(dialog).findByRole("heading", { name: "Annotate image" })).toBeTruthy();
    await user.click(within(dialog).getByRole("button", { name: "Done" }));
    expect(await within(dialog).findByAltText("dock.jpg")).toBeTruthy();

    // Adding 5 more at once hits the 5-image cap.
    fireEvent.change(within(dialog).getByLabelText("Add image"), {
      target: { files: [makePngFile("a.png"), makePngFile("b.png"), makePngFile("c.png"), makePngFile("d.png"), makePngFile("e.png")] },
    });
    expect(within(dialog).getByText("Attach at most 5 images.")).toBeTruthy();
    const list = within(dialog).getByRole("list", { name: "Attached images" });
    expect(within(list).getAllByRole("listitem")).toHaveLength(5);

    // Removing one image drops the count to 4 and clears the error.
    await user.click(within(list).getByRole("button", { name: /Remove dock\.jpg/ }));
    expect(within(list).getAllByRole("listitem")).toHaveLength(4);
    expect(within(dialog).queryByText("Attach at most 5 images.")).toBeNull();

    // Pasting more images past 5 still caps at 5.
    dispatchPaste([makePngFile("f.png"), makePngFile("g.png")]);
    await user.click(await within(dialog).findByRole("button", { name: "Done" }));
    expect(within(dialog).getByText("Attach at most 5 images.")).toBeTruthy();
    expect(within(within(dialog).getByRole("list", { name: "Attached images" })).getAllByRole("listitem")).toHaveLength(5);
  });

  it("shows server image field errors and keeps draft on 429", async () => {
    let attempts = 0;
    server.use(http.post(`${API}/feedback`, () => {
      attempts += 1;
      if (attempts === 1) {
        return HttpResponse.json({ message: "Attach PNG or JPEG images only.", field: "images" }, { status: 400 });
      }
      return HttpResponse.json({ message: "You sent 100 messages in the last hour. Send this message later." }, { status: 429 });
    }));

    const { user } = app();
    await user.click(await screen.findByRole("button", { name: "Feedback" }));
    const dialog = screen.getByRole("dialog", { name: "Send feedback" });
    dispatchPaste([makePngFile("shot.png")]);
    await user.click(await within(dialog).findByRole("button", { name: "Done" }));
    await user.type(within(dialog).getByLabelText("Your message"), "Broken chart.");

    await user.click(within(dialog).getByRole("button", { name: "Send" }));
    expect(await within(dialog).findByText("Attach PNG or JPEG images only.")).toBeTruthy();

    await user.click(within(dialog).getByRole("button", { name: "Send" }));
    expect(await screen.findByText("You sent 100 messages in the last hour. Send this message later.")).toBeTruthy();
    expect(within(dialog).getByRole("list", { name: "Attached images" })).toBeTruthy();
  });

  it("attaches a picture of the page on its own, and the person can draw on it", async () => {
    let raw = "";
    server.use(http.post(`${API}/feedback`, async ({ request }) => {
      raw = await request.text();
      return new HttpResponse(null, { status: 204 });
    }));
    capturePage.mockResolvedValue(makePngFile("page-screenshot.png"));
    const { user } = app();
    await user.click(await screen.findByRole("button", { name: "Feedback" }));
    const dialog = screen.getByRole("dialog", { name: "Send feedback" });

    // The form stays in view: drawing is the person's choice.
    expect(await within(dialog).findByAltText("This page")).toBeTruthy();
    expect(within(dialog).queryByText("Taking a picture of this page…")).toBeNull();
    expect(within(dialog).getByLabelText("Your message")).toBeTruthy();

    await user.click(within(dialog).getByRole("button", { name: "Draw on it" }));
    fireEvent.pointerDown(within(dialog).getByLabelText("Drawing canvas"), { pointerId: 1, pointerType: "mouse", button: 0, clientX: 5, clientY: 5 });
    fireEvent.pointerUp(within(dialog).getByLabelText("Drawing canvas"), { pointerId: 1, pointerType: "mouse" });
    await user.click(within(dialog).getByRole("button", { name: "Done" }));
    expect(HTMLCanvasElement.prototype.toBlob).toHaveBeenCalled();

    await user.type(within(dialog).getByLabelText("Your message"), "Look here.");
    await user.click(within(dialog).getByRole("button", { name: "Send" }));
    expect(await screen.findByText("Thank you. We got your message.")).toBeTruthy();
    expect(raw.match(/name="images"; filename="[^"]+"\r\nContent-Type: image\/png/g)).toHaveLength(1);
  });

  it("sends no picture after the person removes it", async () => {
    let contentType = "";
    server.use(http.post(`${API}/feedback`, ({ request }) => {
      contentType = request.headers.get("content-type") ?? "";
      return new HttpResponse(null, { status: 204 });
    }));
    capturePage.mockResolvedValue(makePngFile("page-screenshot.png"));
    const { user } = app();
    await user.click(await screen.findByRole("button", { name: "Feedback" }));
    const dialog = screen.getByRole("dialog", { name: "Send feedback" });
    await user.click(await within(dialog).findByRole("button", { name: "Remove the picture of this page" }));
    expect(within(dialog).queryByAltText("This page")).toBeNull();
    await user.type(within(dialog).getByLabelText("Your message"), "No picture.");
    await user.click(within(dialog).getByRole("button", { name: "Send" }));
    expect(await screen.findByText("Thank you. We got your message.")).toBeTruthy();
    expect(contentType).toContain("application/json");
  });

  it("waits for a slow picture when the person sends first", async () => {
    let raw = "";
    server.use(http.post(`${API}/feedback`, async ({ request }) => {
      raw = await request.text();
      return new HttpResponse(null, { status: 204 });
    }));
    let finish!: (file: File) => void;
    capturePage.mockReturnValue(new Promise((resolve) => { finish = resolve; }));
    const { user } = app();
    await user.click(await screen.findByRole("button", { name: "Feedback" }));
    const dialog = screen.getByRole("dialog", { name: "Send feedback" });
    expect(within(dialog).getByText("Taking a picture of this page…")).toBeTruthy();
    await user.type(within(dialog).getByLabelText("Your message"), "Fast.");
    await user.click(within(dialog).getByRole("button", { name: "Send" }));
    expect(raw).toBe("");
    finish(makePngFile("page-screenshot.png"));
    expect(await screen.findByText("Thank you. We got your message.")).toBeTruthy();
    expect(raw).toMatch(/name="images"; filename="[^"]+"\r\nContent-Type: image\/png/);
  });

  it("says when it could not take the picture, and still sends", async () => {
    server.use(http.post(`${API}/feedback`, () => new HttpResponse(null, { status: 204 })));
    const { user } = app();
    await user.click(await screen.findByRole("button", { name: "Feedback" }));
    const dialog = screen.getByRole("dialog", { name: "Send feedback" });
    expect(await within(dialog).findByText(/We could not take a picture of this page/)).toBeTruthy();
    await user.type(within(dialog).getByLabelText("Your message"), "Words only.");
    await user.click(within(dialog).getByRole("button", { name: "Send" }));
    expect(await screen.findByText("Thank you. We got your message.")).toBeTruthy();
  });
});
