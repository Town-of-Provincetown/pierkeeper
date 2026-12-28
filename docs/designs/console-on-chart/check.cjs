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
    assert.equal(await page.locator("#rail .dock-buttons button:visible").count(), 4);
  }
  await page.locator("#drawer").evaluate(el => Promise.all(el.getAnimations().map(a => a.finished)));
  await checkTopNav();
  const rail = await box("rail");
  const position = () => page.locator("#prototype").getAttribute("data-dock");
  const stops = { retracted: rail.y + rail.height, visor: height / 4, half: height / 2, full: height - rail.y };
  await page.locator("#tour").click();
  for (const stop of ["visor", "half", "full", "half", "visor", "retracted"]) {
    await page.waitForSelector('[data-dock="' + stop + '"]', { timeout: 4000 });
    await page.evaluate(() => Promise.all(document.getAnimations().filter(a => a.transitionProperty === "height").map(a => a.finished)));
    await checkTopNav();
    assert.deepEqual(await box("rail"), rail);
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
  await page.locator("[data-a=dock-visor]").click();
  await page.locator("[data-a=dock-full]").click();
  assert.equal(await page.locator("#note").inputValue(), "Keep this draft");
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
