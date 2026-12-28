// From the repository root, run node scripts/render-brand.cjs after replacing the two SVGs.
const { createRequire } = require("node:module");
const { chromium } = createRequire(require.resolve("../e2e/package.json"))("@playwright/test");
const { readFileSync, writeFileSync } = require("node:fs");

const source = (name) => readFileSync("web/src/tideline/" + name, "utf8");
const mark = source("keeper.svg");
const wordmark = source("wordmark.svg");
const cleat = mark.match(/<path [^>]*\/>/)[0].replace("#0D1B1E", "#FBFCFB");

// Leave a full pixel of clear space across the ball at 16 px.
const icon = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64" width="64" height="64" role="img" aria-label="PierKeeper">
  <rect width="64" height="64" rx="14" fill="#0D1B1E"/>
  <g transform="translate(32 32) scale(.86) translate(-32 -34.5)">
    ${cleat}
    <path fill="#F0479F" d="M21.1 16.9A11.7 11.7 0 0 1 42.9 16.9Q32 18.7 21.1 16.9ZM20.47 23.1Q32 24.9 43.53 23.1A11.7 11.7 0 0 1 20.47 23.1Z"/>
  </g>
</svg>
`;
const card = `<svg xmlns="http://www.w3.org/2000/svg" width="1200" height="630">
  <rect width="1200" height="630" fill="#EDF0EF"/>
  <image href="data:image/svg+xml;base64,${Buffer.from(wordmark).toString("base64")}" x="140" y="116" width="920" height="204"/>
  <text x="600" y="401" font-family="Geist" font-size="42" text-anchor="middle" fill="#3F5157">Municipal harbor and mooring management</text>
  <path id="wave" d="M0 548 ${"q30 -13 60 0 t60 0 ".repeat(10)}" stroke="#B5D3DE" stroke-width="7" fill="none"/>
  <use href="#wave" y="40" opacity=".6"/>
</svg>`;

async function render() {
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH });
  try {
    const page = await browser.newPage();
    const font = readFileSync("web/src/tideline/fonts/Geist-Variable.woff2").toString("base64");
    async function png(svg, width, height = width) {
      await page.setContent(`<style>@font-face{font-family:Geist;src:url(data:font/woff2;base64,${font})}
        body{margin:0}body>svg{width:${width}px;height:${height}px}</style>${svg}`);
      await page.evaluate(() => document.fonts.ready);
      return page.screenshot({ omitBackground: true, clip: { x: 0, y: 0, width, height } });
    }
    writeFileSync("backend/internal/webui/keeper.png", await png(mark, 240));
    writeFileSync("web/public/og-image.png", await png(card, 1200, 630));
    writeFileSync("web/public/favicon.svg", icon);
    writeFileSync("web/public/apple-touch-icon.png", await png(icon.replace('rx="14"', ''), 180));
    const sizes = [16, 32, 48];
    const frames = await Array.fromAsync(sizes, (size) => png(icon, size));
    writeFileSync("web/public/favicon-32.png", frames[1]);
    // ICO directory followed by the three PNG frames.
    const header = Buffer.alloc(6 + 16 * sizes.length);
    header.writeUInt16LE(1, 2);
    header.writeUInt16LE(sizes.length, 4);
    let offset = header.length;
    frames.forEach((frame, i) => {
      const entry = 6 + 16 * i;
      header[entry] = header[entry + 1] = sizes[i];
      header.writeUInt16LE(1, entry + 4);
      header.writeUInt16LE(32, entry + 6);
      header.writeUInt32LE(frame.length, entry + 8);
      header.writeUInt32LE(offset, entry + 12);
      offset += frame.length;
    });
    writeFileSync("web/public/favicon.ico", Buffer.concat([header, ...frames]));
  } finally {
    await browser.close();
  }
}

render();
