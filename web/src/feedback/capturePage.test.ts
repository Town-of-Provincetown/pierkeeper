import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { registerMapSnapshot } from "../map/mapSnapshots";
import { capturePage } from "./capturePage";

type Options = {
  width: number;
  height: number;
  scale: number;
  ignoreElements: (el: Element) => boolean;
  onclone: (doc: Document) => void;
};
const html2canvas = vi.hoisted(() => vi.fn());
vi.mock("html2canvas-pro", () => ({ default: html2canvas }));

const origGetContext = HTMLCanvasElement.prototype.getContext;
const drawn: [HTMLCanvasElement, unknown][] = [];
let png: Blob | null;

beforeEach(() => {
  drawn.length = 0;
  png = new Blob(["png"], { type: "image/png" });
  HTMLCanvasElement.prototype.getContext = function (this: HTMLCanvasElement) {
    return { drawImage: (source: unknown) => drawn.push([this, source]) };
  } as unknown as typeof origGetContext;
  html2canvas.mockReset();
  html2canvas.mockResolvedValue({ toBlob: (done: BlobCallback) => done(png) });
});

afterEach(() => {
  HTMLCanvasElement.prototype.getContext = origGetContext;
  document.body.innerHTML = "";
  vi.restoreAllMocks();
});

// The html2canvas call of the last capture, with a copy of the page as html2canvas makes it.
function lastCapture() {
  const options = html2canvas.mock.calls.at(-1)![1] as Options;
  const copy = document.implementation.createHTMLDocument();
  copy.body.innerHTML = document.body.innerHTML;
  return { options, copy };
}

describe("capturePage", () => {
  it("gives a PNG of the window and leaves out the dialog and the button", async () => {
    document.body.innerHTML = `<main>Page</main><div data-dialog-root="true"></div><button data-feedback-button="true"></button>`;
    const file = await capturePage();
    expect(file.name).toBe("page-screenshot.png");
    expect(file.type).toBe("image/png");
    const { options } = lastCapture();
    expect(options).toMatchObject({ width: window.innerWidth, height: window.innerHeight });
    expect(Math.max(options.width, options.height) * options.scale).toBeLessThanOrEqual(2048);
    expect(Array.from(document.body.children, (el) => options.ignoreElements(el))).toEqual([false, true, true]);
  });

  it("copies each live map at once and draws it in the copy of the page", async () => {
    document.body.innerHTML = `<canvas id="map" width="40" height="20"></canvas>`;
    const canvas = document.querySelector("canvas")!;
    const redraw = vi.fn();
    vi.spyOn(console, "error").mockImplementation(() => {});
    const stops = [
      registerMapSnapshot({ redraw, getCanvas: () => canvas }),
      registerMapSnapshot({ redraw, getCanvas: () => { throw new Error("context lost"); } }),
    ];
    let copy!: Document;
    html2canvas.mockImplementation(async (_el: Element, options: Options) => {
      copy = lastCapture().copy;
      options.onclone(copy);
      return { toBlob: (done: BlobCallback) => done(png) };
    });

    const pending = capturePage();
    // Before the first await: the map must not lose its picture.
    expect(redraw).toHaveBeenCalledTimes(1);
    expect(drawn[0][1]).toBe(canvas);
    await pending;
    expect(drawn[1]).toEqual([copy.querySelector("canvas"), drawn[0][0]]);
    expect(canvas.getAttributeNames()).toEqual(["id", "width", "height"]);

    for (const stop of stops) stop();
    await capturePage();
    expect(redraw).toHaveBeenCalledTimes(1);
  });

  it("hides secrets in the picture and keeps them on the page", async () => {
    document.body.innerHTML = `
      <input type="password" value="hunter2"><input autocomplete="one-time-code" value="123456">
      <input id="name" value="Jane"><code data-screenshot-hide>key-123</code><img data-screenshot-hide alt="">`;
    await capturePage();
    const { options, copy } = lastCapture();
    options.onclone(copy);
    expect(Array.from(copy.querySelectorAll("input"), (el) => el.value)).toEqual(["", "", "Jane"]);
    expect(copy.querySelector("code")!.textContent).toBe("Hidden");
    expect(copy.querySelector("img")!.style.visibility).toBe("hidden");
    expect(document.querySelector("code")!.textContent).toBe("key-123");
  });

  it("fails when the browser makes no picture", async () => {
    png = null;
    await expect(capturePage()).rejects.toThrow("The browser made no picture of the page.");
  });
});
