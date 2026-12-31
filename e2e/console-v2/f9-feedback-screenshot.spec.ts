import { expect, test } from "./fixtures";
import { waitForChartReady } from "./helpers";

test.describe("F9: Feedback with a picture of the page", () => {
  for (const [name, width, height] of [["desktop", 1440, 900], ["phone", 390, 844]] as const) {
    test(`[Tier 1] F9-${name} The picture holds the page and the live chart, without the dialog`, async ({ page, consoleApp }) => {
      await page.setViewportSize({ width, height });
      await consoleApp.gotoTown("/");
      await waitForChartReady(page);
      const before = (await page.screenshot({ scale: "css" })).toString("base64");

      await page.getByRole("button", { name: "Feedback", exact: true }).click();
      const dialog = page.getByRole("dialog", { name: "Send feedback" });
      const picture = dialog.getByAltText("This page");
      await expect(picture).toBeVisible();

      // Compare the picture with the real page on a grid. A blank map or a visible dialog
      // changes most of the points.
      const same = await picture.evaluate(async (img: HTMLImageElement, real) => {
        const pixels = async (src: string) => {
          const el = new Image();
          el.src = src;
          await el.decode();
          const canvas = document.createElement("canvas");
          canvas.width = window.innerWidth;
          canvas.height = window.innerHeight;
          const ctx = canvas.getContext("2d")!;
          ctx.drawImage(el, 0, 0, canvas.width, canvas.height);
          return ctx.getImageData(0, 0, canvas.width, canvas.height).data;
        };
        const [a, b] = [await pixels(img.src), await pixels(`data:image/png;base64,${real}`)];
        let equal = 0;
        let total = 0;
        for (let i = 0; i < a.length; i += 4 * 7) {
          total++;
          if (Math.abs(a[i] - b[i]) + Math.abs(a[i + 1] - b[i + 1]) + Math.abs(a[i + 2] - b[i + 2]) < 24) equal++;
        }
        return equal / total;
      }, before);
      expect(same).toBeGreaterThan(0.93);

      // Draw on it and send it.
      await dialog.getByRole("button", { name: "Draw on it" }).click();
      const canvas = dialog.getByLabel("Drawing canvas");
      await expect(dialog.getByRole("button", { name: "Done" })).toBeInViewport({ ratio: 1 });
      await dialog.getByRole("button", { name: "Arrow" }).click();
      const box = (await canvas.boundingBox())!;
      await page.mouse.move(box.x + box.width * 0.3, box.y + box.height * 0.3);
      await page.mouse.down();
      await page.mouse.move(box.x + box.width * 0.6, box.y + box.height * 0.6, { steps: 5 });
      await page.mouse.up();
      await dialog.getByRole("button", { name: "Done" }).click();
      await expect(picture).toBeVisible();
      await dialog.getByLabel("Your message").fill("See the arrow.");
      const sent = page.waitForRequest((r) => r.url().endsWith("/feedback") && r.method() === "POST");
      await dialog.getByRole("button", { name: "Send", exact: true }).click();
      expect((await sent).headers()["content-type"]).toContain("multipart/form-data");
      await expect(page.getByText("Thank you. We got your message.")).toBeVisible();
      expect(consoleApp.pageErrors).toEqual([]);
    });
  }
});
