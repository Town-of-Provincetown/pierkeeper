import { describe, expect, it } from "vitest";
import { pointInPicture } from "./ImageAnnotator";

// A tall phone screen in a wide box leaves bands beside the picture. The line must start under
// the pointer, not beside it.
describe("pointInPicture", () => {
  it("leaves out the bands beside a tall picture", () => {
    const box = { left: 10, top: 20, width: 400, height: 200 };
    const canvas = { width: 100, height: 200 };
    expect(pointInPicture(box, canvas, 160, 20)).toEqual({ x: 0, y: 0 });
    expect(pointInPicture(box, canvas, 260, 220)).toEqual({ x: 100, y: 200 });
  });

  it("leaves out the bands above and below a wide picture", () => {
    const box = { left: 0, top: 0, width: 200, height: 200 };
    expect(pointInPicture(box, { width: 400, height: 200 }, 100, 50)).toEqual({ x: 200, y: 0 });
  });
});
