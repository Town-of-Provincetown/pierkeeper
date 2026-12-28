// Check the standalone study without starting PierKeeper or connecting to a map service.
const assert = require("node:assert/strict");
const { readFileSync } = require("node:fs");
const { createRequire } = require("node:module");
const fromE2E = createRequire(require.resolve("../../../e2e/package.json"));
// Use the workspace test dependency or standalone Playwright for design-only reviews.
const { chromium } = fromE2E(process.env.STANDALONE_PLAYWRIGHT ? "playwright" : "@playwright/test");
const html = readFileSync(require.resolve("./mockup.html"), "utf8");

async function check(browser, width, height) {
  const page = await browser.newPage({ viewport: { width, height } });
  const errors = [];
  page.on("pageerror", error => errors.push(error.message));
  await page.setContent(html);
  const box = id => page.locator("#" + id).boundingBox();
  async function checkTopNav() {
    // The transparent header relies on the drawer for its glass, even at rest.
    const glass = await page.locator("#drawer").evaluate(el => {
      const style = getComputedStyle(el);
      return { opacity: style.opacity, visibility: style.visibility, background: style.backgroundColor };
    });
    assert.equal(glass.opacity, "1", "Top Nav glass must stay visible");
    assert.equal(glass.visibility, "visible");
    assert.notEqual(glass.background, "rgba(0, 0, 0, 0)");
    assert.ok(await page.locator("#rail .brand svg").isVisible());
    assert.equal(await page.locator("#rail .dock-buttons button:visible").count(), 6);
  }
  await page.locator("#drawer").evaluate(el => Promise.all(el.getAnimations().map(a => a.finished)));
  await checkTopNav();
  const rail = await box("rail");
  const position = () => page.locator("#prototype").getAttribute("data-dock");
  const stops = { retracted: rail.y + rail.height, visor: height / 4, half: height / 2, left: height - rail.y, right: height - rail.y, full: height - rail.y };
  const chartTransform = () => page.locator("#world").getAttribute("transform");
  const initialChart = await chartTransform();
  async function checkSide(side) {
    const body = await box("drawer .workspace");
    const expectedWidth = width < 768 ? Math.min(width * .78, width - 94) : rail.width * .4;
    assert.ok(Math.abs(body.width - expectedWidth) < 1);
    assert.equal(body.y, rail.y + rail.height);
    assert.ok(Math.abs(body.x - (side === "left" ? rail.x : width - rail.x - body.width)) < 1);
    const grip = await box("grip");
    assert.ok(Math.abs(grip.x + grip.width / 2 - body.x - body.width / 2) < 1);
    // Check both sides of the seam and ensure glass cannot intercept the exposed chart.
    const underGlass = (x, y) => page.evaluate(([x, y]) =>
      document.elementsFromPoint(x, y).includes(document.querySelector("#drawer")), [x, y]);
    const center = body.x + body.width / 2;
    const outside = side === "left" ? width - 40 : 40;
    for (const y of [body.y - 1, body.y + 1, height / 2]) assert.ok(await underGlass(center, y));
    assert.ok(await underGlass(outside, rail.y + rail.height / 2));
    assert.equal(await underGlass(outside, height / 2), false);
    assert.equal(await chartTransform(), initialChart);
  }
  await page.locator("#tour").click();
  for (const stop of ["left", "retracted", "right", "left", "retracted", "visor", "half", "full", "half", "visor", "retracted"]) {
    await page.waitForSelector('[data-dock="' + stop + '"]', { timeout: 4000 });
    await page.evaluate(() => Promise.all(document.getAnimations().filter(a => ["height", "left", "--cut-left", "--cut-right"].includes(a.transitionProperty)).map(a => a.finished)));
    await checkTopNav();
    assert.deepEqual(await box("rail"), rail);
    if (["left", "right"].includes(stop)) await checkSide(stop);
    const panel = await box("drawer");
    const grip = await box("grip");
    for (const key of ["x", "width", "y"]) assert.equal(panel[key], rail[key]);
    assert.ok(Math.abs(panel.y + panel.height - stops[stop]) < 1, stop);
    assert.ok(Math.abs(grip.y + grip.height / 2 + rail.height / 2 - stops[stop]) < 1, stop);
  }
  await page.emulateMedia({ reducedMotion: "reduce" });
  await page.locator("#grip").click();
  assert.equal(await position(), "visor");
  assert.equal((await box("drawer")).height, stops.visor - rail.y);
  await page.keyboard.press("ArrowDown");
  const grip = await box("grip");
  await page.mouse.move(width / 2, grip.y + grip.height / 2);
  await page.mouse.down();
  await page.mouse.move(width / 2, height * 0.9, { steps: 6 });
  assert.equal(await position(), "full");
  await page.keyboard.press("Escape");
  await page.mouse.up();
  assert.equal(await position(), "half");
  await page.locator("#tour").click();
  await page.locator("[data-a=dock-full]").click();
  assert.match(await page.locator("#tour").innerText(), /Play tour/);
  await page.locator("#note").fill("Keep this draft");
  await page.locator("[data-a=dock-left]").click();
  await checkSide("left");
  await page.keyboard.press("ArrowRight");
  await checkSide("right");
  await page.keyboard.press("l");
  assert.equal(await position(), "left");
  await page.keyboard.press("r");
  assert.equal(await position(), "right");
  await page.locator("[data-a=dock-visor]").click();
  await page.locator("[data-a=dock-full]").click();
  assert.equal(await page.locator("#note").inputValue(), "Keep this draft");
  for (const side of ["left", "right"]) {
    const handle = await box("grip");
    await page.mouse.move(handle.x + handle.width / 2, handle.y + handle.height / 2);
    await page.mouse.down();
    await page.mouse.move(side === "left" ? 35 : width - 35, height / 2, { steps: 5 });
    await page.mouse.up();
    assert.equal(await position(), side);
    await checkSide(side);
  }
  assert.deepEqual(errors, []);
  await page.close();
  console.log(width, "passed");
}

(async () => {
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH });
  try {
    await Promise.all([check(browser, 1440, 900), check(browser, 390, 844)]);
  } finally {
    await browser.close();
  }
})();
